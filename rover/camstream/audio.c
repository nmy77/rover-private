/*
 * audio.c - EarthRover Mini+ microphone and speaker (RV1106 acodec, ALSA hw:0,0) via the Rockchip MPI.
 * Parameters match the stock firmware:
 *   16 kHz, 16 bit, stereo (2nd channel = hardware reference for AEC), 640 samples/frame, 4 frames
 *   microphone: VQE from /oem/usr/share/vqefiles/config_aivqe.json (AEC + AGC)
 *   speaker: VQE AGC from /oem/usr/share/vqefiles/config_aoagc.json, resampling to 16 kHz
 *   amplifier: echo ncn|shutdown > /sys/bus/platform/devices/spk-ctl/mode
 * Network: Opus 16 kHz mono, 20 ms frames.
 */
#include <errno.h>
#include <pthread.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include <opus.h>

#include "rk_mpi_ai.h"
#include "rk_mpi_ao.h"
#include "rk_mpi_mb.h"
#include "rk_mpi_sys.h"

#include "audio.h"

#define RATE 16000
#define FRAME_PTS 640  /* samples per channel in one MPI frame (40 ms) */
#define OPUS_FRAME 320 /* 20 ms */
#define AI_DEV 0
#define AI_CHN 0
#define AO_DEV 0
#define AO_CHN 0

static const char *SPK_CTL = "/sys/bus/platform/devices/spk-ctl/mode";

/* ---------- microphone ---------- */
static volatile int g_mic_on;
static pthread_t g_mic_thr;
static OpusEncoder *g_enc;
static int g_mic_kbps = 24;

/* ---------- speaker ---------- */
static volatile int g_spk_on;
static pthread_t g_spk_thr;
static OpusDecoder *g_dec;
static pthread_mutex_t g_rb_lock = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t g_rb_cond = PTHREAD_COND_INITIALIZER;
#define RB_CAP (RATE * 2) /* 2 s */
static int16_t g_rb[RB_CAP];
static int g_rb_r, g_rb_w, g_rb_n;

static void (*g_emit)(int cam, int flags, const void *data, uint32_t len);

static void spk_amp(int on) {
	FILE *f = fopen(SPK_CTL, "w");
	if (!f) {
		fprintf(stderr, "audio: %s: %s\n", SPK_CTL, strerror(errno));
		return;
	}
	fputs(on ? "ncn" : "shutdown", f);
	fclose(f);
}

static void fill_attr(AIO_ATTR_S *a) {
	memset(a, 0, sizeof(*a));
	a->soundCard.channels = 2;
	a->soundCard.sampleRate = RATE;
	a->soundCard.bitWidth = AUDIO_BIT_WIDTH_16;
	a->enSamplerate = (AUDIO_SAMPLE_RATE_E)RATE;
	a->enBitwidth = AUDIO_BIT_WIDTH_16;
	a->enSoundmode = AUDIO_SOUND_MODE_STEREO;
	a->u32EXFlag = 0;
	a->u32FrmNum = 4;
	a->u32PtNumPerFrm = FRAME_PTS;
	a->u32ChnCnt = 2;
	snprintf((char *)a->u8CardName, sizeof(a->u8CardName), "hw:0,0");
}

void audio_init(void (*emit)(int, int, const void *, uint32_t)) { g_emit = emit; }

/* ================= MICROPHONE ================= */

static void *mic_thread(void *arg) {
	(void)arg;
	int16_t acc[OPUS_FRAME * 4];
	int accn = 0;
	unsigned char pkt[400];
	int logged = 0;
	unsigned frames = 0, bytes = 0, errs = 0;
	time_t last = time(NULL);
	while (g_mic_on) {
		AUDIO_FRAME_S fr;
		memset(&fr, 0, sizeof(fr));
		if (RK_MPI_AI_GetFrame(AI_DEV, AI_CHN, &fr, NULL, 200) != RK_SUCCESS) {
			errs++;
			continue;
		}
		const int16_t *d = (const int16_t *)RK_MPI_MB_Handle2VirAddr(fr.pMbBlk);
		size_t mbsz = (size_t)RK_MPI_MB_GetSize(fr.pMbBlk);
		size_t total = fr.u32Len;
		if (mbsz && total > mbsz)
			total = mbsz;
		int ch = fr.enSoundMode == AUDIO_SOUND_MODE_MONO ? 1 : 2;
		if (!logged) {
			fprintf(stderr, "audio: mic frame len %u mb %zu mode %d bw %d\n", fr.u32Len, mbsz, fr.enSoundMode,
			        fr.enBitWidth);
			logged = 1;
		}
		int n = d ? (int)(total / (2 * ch)) : 0;
		for (int i = 0; i < n; i++) {
			acc[accn++] = d[i * ch]; /* left channel = microphone (after VQE) */
			if (accn == OPUS_FRAME) {
				int len = opus_encode(g_enc, acc, OPUS_FRAME, pkt, sizeof(pkt));
				if (len > 0 && g_emit) {
					g_emit(2, 4, pkt, (uint32_t)len);
					bytes += len;
				}
				accn = 0;
			}
		}
		RK_MPI_AI_ReleaseFrame(AI_DEV, AI_CHN, &fr, NULL);
		frames++;
		if (time(NULL) - last >= 10) {
			fprintf(stderr, "audio: mic stat frames %u kB %u err %u\n", frames, bytes / 1024, errs);
			frames = bytes = errs = 0;
			last = time(NULL);
		}
	}
	return NULL;
}

int audio_mic_start(int volume, int kbps) {
	if (g_mic_on)
		return 0;
	if (kbps > 6 && kbps < 128)
		g_mic_kbps = kbps;
	int err;
	if (!g_enc) {
		g_enc = opus_encoder_create(RATE, 1, OPUS_APPLICATION_VOIP, &err);
		if (!g_enc) {
			fprintf(stderr, "audio: opus_encoder_create %d\n", err);
			return -1;
		}
		opus_encoder_ctl(g_enc, OPUS_SET_COMPLEXITY(5));
		opus_encoder_ctl(g_enc, OPUS_SET_SIGNAL(OPUS_SIGNAL_VOICE));
		opus_encoder_ctl(g_enc, OPUS_SET_INBAND_FEC(1));
		opus_encoder_ctl(g_enc, OPUS_SET_PACKET_LOSS_PERC(5));
	}
	opus_encoder_ctl(g_enc, OPUS_SET_BITRATE(g_mic_kbps * 1000));

	AIO_ATTR_S a;
	fill_attr(&a);
	int r = RK_MPI_AI_SetPubAttr(AI_DEV, &a);
	if (r) {
		fprintf(stderr, "audio: AI_SetPubAttr %#x\n", r);
		return -1;
	}
	if ((r = RK_MPI_AI_Enable(AI_DEV))) {
		fprintf(stderr, "audio: AI_Enable %#x\n", r);
		return -1;
	}
	AI_CHN_PARAM_S p;
	memset(&p, 0, sizeof(p));
	p.s32UsrFrmDepth = 4; /* enables RK_MPI_AI_GetFrame */
	p.enLoopbackMode = 0;
	if ((r = RK_MPI_AI_SetChnParam(AI_DEV, AI_CHN, &p)))
		fprintf(stderr, "audio: AI_SetChnParam %#x\n", r);

	AI_VQE_CONFIG_S v;
	memset(&v, 0, sizeof(v));
	v.enCfgMode = AIO_VQE_CONFIG_LOAD_FILE;
	v.s32WorkSampleRate = RATE;
	v.s32FrameSample = RATE * 10 / 1000;
	snprintf(v.aCfgFile, sizeof(v.aCfgFile), "/oem/usr/share/vqefiles/config_aivqe.json");
	if ((r = RK_MPI_AI_SetVqeAttr(AI_DEV, AI_CHN, AO_DEV, AO_CHN, &v)) == 0 &&
	    (r = RK_MPI_AI_EnableVqe(AI_DEV, AI_CHN)) == 0) {
		AI_VQE_MOD_ENABLE_S m;
		memset(&m, 0, sizeof(m));
		m.bAec = RK_TRUE; /* same as the stock firmware: AEC + AGC */
		m.bAgc = RK_TRUE;
		if ((r = RK_MPI_AI_SetVqeModuleEnable(AI_DEV, AI_CHN, &m)))
			fprintf(stderr, "audio: AI_SetVqeModuleEnable %#x\n", r);
	} else {
		fprintf(stderr, "audio: AI VQE %#x (continuing without AEC)\n", r);
	}
	if ((r = RK_MPI_AI_EnableChn(AI_DEV, AI_CHN))) {
		fprintf(stderr, "audio: AI_EnableChn %#x\n", r);
		RK_MPI_AI_Disable(AI_DEV);
		return -1;
	}
	RK_MPI_AI_SetVolume(AI_DEV, volume > 0 ? volume : 100);
	g_mic_on = 1;
	pthread_create(&g_mic_thr, NULL, mic_thread, NULL);
	fprintf(stderr, "audio: mic on (vol %d, %d kb/s)\n", volume, g_mic_kbps);
	return 0;
}

void audio_mic_stop(void) {
	if (!g_mic_on)
		return;
	g_mic_on = 0;
	pthread_join(g_mic_thr, NULL);
	RK_MPI_AI_DisableVqe(AI_DEV, AI_CHN);
	RK_MPI_AI_DisableChn(AI_DEV, AI_CHN);
	RK_MPI_AI_Disable(AI_DEV);
	fprintf(stderr, "audio: mic off\n");
}

void audio_mic_volume(int v) {
	if (g_mic_on)
		RK_MPI_AI_SetVolume(AI_DEV, v);
}

/* ================= SPEAKER ================= */

static RK_S32 free_cb(void *opaque) {
	free(opaque);
	return 0;
}

static void *spk_thread(void *arg) {
	(void)arg;
	int primed = 0;
	while (g_spk_on) {
		int16_t mono[FRAME_PTS];
		pthread_mutex_lock(&g_rb_lock);
		/* jitter buffer: wait for 120 ms initially, then play in 40 ms chunks */
		while (g_spk_on && (g_rb_n < FRAME_PTS || (!primed && g_rb_n < RATE * 120 / 1000))) {
			if (g_rb_n == 0)
				primed = 0;
			pthread_cond_wait(&g_rb_cond, &g_rb_lock);
		}
		if (!g_spk_on) {
			pthread_mutex_unlock(&g_rb_lock);
			break;
		}
		primed = 1;
		for (int i = 0; i < FRAME_PTS; i++) {
			mono[i] = g_rb[g_rb_r];
			g_rb_r = (g_rb_r + 1) % RB_CAP;
		}
		g_rb_n -= FRAME_PTS;
		pthread_mutex_unlock(&g_rb_lock);

		size_t sz = FRAME_PTS * 2 * sizeof(int16_t);
		int16_t *st = malloc(sz);
		if (!st)
			continue;
		for (int i = 0; i < FRAME_PTS; i++)
			st[2 * i] = st[2 * i + 1] = mono[i];
		MB_EXT_CONFIG_S ext;
		memset(&ext, 0, sizeof(ext));
		ext.pFreeCB = free_cb;
		ext.pOpaque = st;
		ext.pu8VirAddr = (RK_U8 *)st;
		ext.u64Size = sz;
		AUDIO_FRAME_S fr;
		memset(&fr, 0, sizeof(fr));
		if (RK_MPI_SYS_CreateMB(&fr.pMbBlk, &ext) != RK_SUCCESS) {
			free(st);
			continue;
		}
		fr.u32Len = sz;
		fr.enBitWidth = AUDIO_BIT_WIDTH_16;
		fr.enSoundMode = AUDIO_SOUND_MODE_STEREO;
		fr.s32SampleRate = RATE;
		fr.bBypassMbBlk = RK_TRUE;
		RK_MPI_AO_SendFrame(AO_DEV, AO_CHN, &fr, 500);
		RK_MPI_MB_ReleaseMB(fr.pMbBlk);
	}
	return NULL;
}

int audio_spk_start(int volume) {
	if (g_spk_on)
		return 0;
	int err;
	if (!g_dec) {
		g_dec = opus_decoder_create(RATE, 1, &err);
		if (!g_dec) {
			fprintf(stderr, "audio: opus_decoder_create %d\n", err);
			return -1;
		}
	}
	AIO_ATTR_S a;
	fill_attr(&a);
	int r = RK_MPI_AO_SetPubAttr(AO_DEV, &a);
	if (r)
		fprintf(stderr, "audio: AO_SetPubAttr %#x\n", r);
	if ((r = RK_MPI_AO_Enable(AO_DEV))) {
		fprintf(stderr, "audio: AO_Enable %#x\n", r);
		return -1;
	}
	AO_CHN_PARAM_S p;
	memset(&p, 0, sizeof(p));
	RK_MPI_AO_SetChnParams(AO_DEV, AO_CHN, &p);
	if ((r = RK_MPI_AO_EnableChn(AO_DEV, AO_CHN))) {
		fprintf(stderr, "audio: AO_EnableChn %#x\n", r);
		RK_MPI_AO_Disable(AO_DEV);
		return -1;
	}
	if ((r = RK_MPI_AO_EnableReSmp(AO_DEV, AO_CHN, (AUDIO_SAMPLE_RATE_E)RATE)))
		fprintf(stderr, "audio: AO_EnableReSmp %#x\n", r);
	RK_MPI_AO_SetVolume(AO_DEV, volume > 0 ? volume : 100);
	AO_VQE_CONFIG_S v;
	memset(&v, 0, sizeof(v));
	v.enCfgMode = AIO_VQE_CONFIG_LOAD_FILE;
	v.s32WorkSampleRate = RATE;
	v.s32FrameSample = RATE * 10 / 1000;
	snprintf(v.aCfgFile, sizeof(v.aCfgFile), "/oem/usr/share/vqefiles/config_aoagc.json");
	if ((r = RK_MPI_AO_SetVqeAttr(AO_DEV, AO_CHN, &v)) == 0)
		RK_MPI_AO_EnableVqe(AO_DEV, AO_CHN);
	else
		fprintf(stderr, "audio: AO VQE %#x (continuing without AGC)\n", r);

	pthread_mutex_lock(&g_rb_lock);
	g_rb_r = g_rb_w = g_rb_n = 0;
	pthread_mutex_unlock(&g_rb_lock);
	g_spk_on = 1;
	pthread_create(&g_spk_thr, NULL, spk_thread, NULL);
	spk_amp(1);
	fprintf(stderr, "audio: speaker on (vol %d)\n", volume);
	return 0;
}

void audio_spk_stop(void) {
	if (!g_spk_on)
		return;
	spk_amp(0);
	g_spk_on = 0;
	pthread_mutex_lock(&g_rb_lock);
	pthread_cond_broadcast(&g_rb_cond);
	pthread_mutex_unlock(&g_rb_lock);
	pthread_join(g_spk_thr, NULL);
	RK_MPI_AO_DisableVqe(AO_DEV, AO_CHN);
	RK_MPI_AO_DisableReSmp(AO_DEV, AO_CHN);
	RK_MPI_AO_DisableChn(AO_DEV, AO_CHN);
	RK_MPI_AO_Disable(AO_DEV);
	fprintf(stderr, "audio: speaker off\n");
}

void audio_spk_volume(int v) {
	if (g_spk_on)
		RK_MPI_AO_SetVolume(AO_DEV, v);
}

/* one Opus packet from the dashboard -> jitter buffer */
void audio_spk_packet(const unsigned char *data, int len) {
	if (!g_spk_on || !g_dec)
		return;
	int16_t pcm[960];
	int n = opus_decode(g_dec, data, len, pcm, 960, 0);
	if (n <= 0)
		return;
	pthread_mutex_lock(&g_rb_lock);
	if (g_rb_n + n > RATE / 2) { /* more than 500 ms of latency -> drop old samples */
		int drop = g_rb_n + n - RATE / 4;
		g_rb_r = (g_rb_r + drop) % RB_CAP;
		g_rb_n -= drop;
	}
	for (int i = 0; i < n; i++) {
		g_rb[g_rb_w] = pcm[i];
		g_rb_w = (g_rb_w + 1) % RB_CAP;
	}
	g_rb_n += n;
	pthread_cond_signal(&g_rb_cond);
	pthread_mutex_unlock(&g_rb_lock);
}

int audio_active(void) { return g_mic_on || g_spk_on; }
