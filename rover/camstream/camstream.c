/*
 * camstream - EarthRover Mini+ (RV1106) cameras and audio -> H.264 / JPEG / Opus on stdout.
 * Started by roveragent only when a camera or audio is switched on.
 *
 * stdin  (lines):  start <cam> <w> <h> <fps> <kbps> | stop <cam> | idr <cam> | snap <cam> <w> <h> <q>
 *                  spk <0|1> <vol> | mic <0|1> <vol> <kbps> | spkvol <v> | micvol <v>
 *                  aud <len>\n<len bytes of Opus>  (speaker audio) | quit
 * stdout (binary): 0xA5 cam flags 0 | pts_ms u32 BE | len u32 BE | data
 *                  cam 0/1 = front/rear video, cam 2 = microphone audio
 *                  flags bit0 = keyframe (IDR), bit1 = JPEG, bit2 = Opus
 *
 * cam 0 = front, cam 1 = rear. Mapping to VI dev / ISP cam id: env CAMSTREAM_DEV0 / CAMSTREAM_DEV1
 * (default 0 / 1). Mirror the rear camera: CAMSTREAM_MIRROR1=1 (the stock config mirrors video1).
 * IQ files: CAMSTREAM_IQ (default /etc/iqfiles - same as the stock firmware).
 *
 * Built on the Rockchip MPI (rockit) + sample_comm from frodobots-org/earth-rover-mini.
 * NOTE: must not run at the same time as the stock frodobot.bin (it owns the ISP/VI).
 */
#include <errno.h>
#include <stdint.h>
#include <pthread.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <time.h>
#include <unistd.h>

#include "sample_comm.h"
#include "audio.h"

#define NCAM 2
#define CHN_H264(c) ((c) * 2)
#define CHN_JPEG(c) ((c) * 2 + 1)

typedef struct {
	int dev;
	int isp_ready;
	int vi_on;
	int live;
	int w, h;
	SAMPLE_VI_CTX_S vi;
	pthread_t thr;
	volatile int thr_run;
	unsigned frames, keys, errs, multi;
	unsigned long long bytes;
} cam_t;

static cam_t g_cam[NCAM];
static pthread_mutex_t g_out = PTHREAD_MUTEX_INITIALIZER;
static pthread_mutex_t g_lock = PTHREAD_MUTEX_INITIALIZER;
static struct timespec g_t0;
static int g_outfd = 1; /* private copy of stdout - rockit libraries must not write into the video stream */
static const char *g_iq = "/etc/iqfiles";

static uint32_t now_ms(void) {
	struct timespec t;
	clock_gettime(CLOCK_MONOTONIC, &t);
	return (uint32_t)((t.tv_sec - g_t0.tv_sec) * 1000 + (t.tv_nsec - g_t0.tv_nsec) / 1000000);
}

static void put32(uint8_t *p, uint32_t v) {
	p[0] = v >> 24; p[1] = v >> 16; p[2] = v >> 8; p[3] = v;
}

static int write_all(const uint8_t *p, size_t n) {
	while (n) {
		ssize_t w = write(g_outfd, p, n);
		if (w < 0) {
			if (errno == EINTR || errno == EAGAIN) {
				if (errno == EAGAIN)
					usleep(1000);
				continue;
			}
			return -1;
		}
		p += w;
		n -= (size_t)w;
	}
	return 0;
}

static void emit(int cam, int flags, const void *data, uint32_t len) {
	uint8_t h[12] = {0xA5, (uint8_t)cam, (uint8_t)flags, 0};
	if (!data || len == 0 || len > (4u << 20)) {
		fprintf(stderr, "camstream: bad packet cam %d len %u - skipping\n", cam, len);
		return;
	}
	put32(h + 4, now_ms());
	put32(h + 8, len);
	pthread_mutex_lock(&g_out);
	if (write_all(h, 12) || write_all((const uint8_t *)data, len)) {
		int e = errno;
		pthread_mutex_unlock(&g_out);
		fprintf(stderr, "camstream: write to stdout failed (%s), exiting\n", strerror(e));
		_exit(0);
	}
	pthread_mutex_unlock(&g_out);
}

static int isp_up(int c) {
	cam_t *k = &g_cam[c];
	if (k->isp_ready)
		return 0;
#ifdef RKAIQ
	if (SAMPLE_COMM_ISP_Init(k->dev, RK_AIQ_WORKING_MODE_NORMAL, RK_TRUE, (char *)g_iq) != RK_SUCCESS) {
		fprintf(stderr, "camstream: ISP init cam %d (dev %d) failed\n", c, k->dev);
		return -1;
	}
	SAMPLE_COMM_ISP_Run(k->dev);
#endif
	k->isp_ready = 1;
	return 0;
}

/* The ISP (rkaiq) must be restarted together with the VI channel, otherwise the kernel reports
 * "rkisp-vir0: waiting on params stream on event timeout" and no frames arrive. */
static void isp_down(int c) {
	cam_t *k = &g_cam[c];
	if (!k->isp_ready)
		return;
#ifdef RKAIQ
	SAMPLE_COMM_ISP_Stop(k->dev); /* ISP stop before VI stream-off (as required by sample_comm_isp.h) */
#endif
	k->isp_ready = 0;
}

static int vi_up(int c, int w, int h) {
	cam_t *k = &g_cam[c];
	if (k->vi_on)
		return 0;
	memset(&k->vi, 0, sizeof(k->vi));
	k->vi.u32Width = w;
	k->vi.u32Height = h;
	k->vi.s32DevId = k->dev;
	k->vi.u32PipeId = k->dev;
	k->vi.s32ChnId = 0;
	k->vi.stChnAttr.stIspOpt.u32BufCount = 3;
	k->vi.stChnAttr.stIspOpt.enMemoryType = VI_V4L2_MEMORY_TYPE_DMABUF;
	k->vi.stChnAttr.u32Depth = 0;
	k->vi.stChnAttr.enPixelFormat = RK_FMT_YUV420SP;
	k->vi.stChnAttr.enCompressMode = COMPRESS_MODE_NONE;
	k->vi.stChnAttr.stFrameRate.s32SrcFrameRate = -1;
	k->vi.stChnAttr.stFrameRate.s32DstFrameRate = -1;
	int vr = SAMPLE_COMM_VI_CreateChn(&k->vi);
	if (vr != RK_SUCCESS) {
		fprintf(stderr, "camstream: VI create cam %d %dx%d failed ret %#x\n", c, w, h, vr);
		return -1;
	}
	k->vi_on = 1;
	k->w = w;
	k->h = h;
	return 0;
}

static void vi_down(int c) {
	cam_t *k = &g_cam[c];
	if (!k->vi_on)
		return;
	SAMPLE_COMM_VI_DestroyChn(&k->vi);
	k->vi_on = 0;
}

static int bind_vi_venc(int c, int chn, int bind) {
	MPP_CHN_S src = {RK_ID_VI, g_cam[c].dev, 0};
	MPP_CHN_S dst = {RK_ID_VENC, 0, chn};
	return bind ? SAMPLE_COMM_Bind(&src, &dst) : SAMPLE_COMM_UnBind(&src, &dst);
}

static int venc_h264(int c, int w, int h, int fps, int kbps) {
	VENC_CHN_ATTR_S a;
	memset(&a, 0, sizeof(a));
	a.stVencAttr.enType = RK_VIDEO_ID_AVC;
	a.stVencAttr.enPixelFormat = RK_FMT_YUV420SP;
	a.stVencAttr.u32Profile = 66; /* baseline - best WebCodecs compatibility */
	a.stVencAttr.u32PicWidth = w;
	a.stVencAttr.u32PicHeight = h;
	a.stVencAttr.u32VirWidth = w;
	a.stVencAttr.u32VirHeight = h;
	a.stVencAttr.u32MaxPicWidth = w;
	a.stVencAttr.u32MaxPicHeight = h;
	a.stVencAttr.u32StreamBufCnt = 3;
	a.stVencAttr.u32BufSize = w * h / 2;
	if (c == 1 && getenv("CAMSTREAM_MIRROR1") && atoi(getenv("CAMSTREAM_MIRROR1")))
		a.stVencAttr.enMirror = MIRROR_HORIZONTAL;
	a.stRcAttr.enRcMode = VENC_RC_MODE_H264CBR;
	a.stRcAttr.stH264Cbr.u32Gop = fps * 2;
	a.stRcAttr.stH264Cbr.u32BitRate = kbps;
	a.stRcAttr.stH264Cbr.u32SrcFrameRateNum = fps;
	a.stRcAttr.stH264Cbr.u32SrcFrameRateDen = 1;
	a.stRcAttr.stH264Cbr.fr32DstFrameRateNum = fps;
	a.stRcAttr.stH264Cbr.fr32DstFrameRateDen = 1;
	a.stRcAttr.stH264Cbr.u32StatTime = 3;
	a.stGopAttr.enGopMode = VENC_GOPMODE_NORMALP;
	int ret = RK_MPI_VENC_CreateChn(CHN_H264(c), &a);
	if (ret != RK_SUCCESS) {
		fprintf(stderr, "camstream: RK_MPI_VENC_CreateChn(%d) %dx%d ret %#x\n", CHN_H264(c), w, h, ret);
		return -1;
	}
	VENC_RECV_PIC_PARAM_S r = {.s32RecvPicNum = -1};
	ret = RK_MPI_VENC_StartRecvFrame(CHN_H264(c), &r);
	if (ret)
		fprintf(stderr, "camstream: StartRecvFrame ret %#x\n", ret);
	return ret;
}

static int venc_jpeg(int c, int w, int h, int q) {
	VENC_CHN_ATTR_S a;
	memset(&a, 0, sizeof(a));
	a.stVencAttr.enType = RK_VIDEO_ID_JPEG;
	a.stVencAttr.enPixelFormat = RK_FMT_YUV420SP;
	a.stVencAttr.u32PicWidth = w;
	a.stVencAttr.u32PicHeight = h;
	a.stVencAttr.u32VirWidth = w;
	a.stVencAttr.u32VirHeight = h;
	a.stVencAttr.u32MaxPicWidth = w;
	a.stVencAttr.u32MaxPicHeight = h;
	a.stVencAttr.u32StreamBufCnt = 1;
	a.stVencAttr.u32BufSize = w * h;
	if (RK_MPI_VENC_CreateChn(CHN_JPEG(c), &a) != RK_SUCCESS)
		return -1;
	VENC_JPEG_PARAM_S jp;
	memset(&jp, 0, sizeof(jp));
	jp.u32Qfactor = q < 1 ? 1 : (q > 99 ? 99 : q);
	RK_MPI_VENC_SetJpegParam(CHN_JPEG(c), &jp);
	return 0;
}

/* fetch one encoded frame (may consist of several packs) and write it to stdout */
static int pull(int c, int chn, int timeout_ms, int jpeg) {
	VENC_STREAM_S s;
	VENC_PACK_S packs[8];
	memset(&s, 0, sizeof(s));
	memset(packs, 0, sizeof(packs));
	s.pstPack = packs;
	s.u32PackCount = 8;
	int r = RK_MPI_VENC_GetStream(chn, &s, timeout_ms);
	if (r != RK_SUCCESS) {
		if (!jpeg)
			g_cam[c].errs++;
		return -1;
	}
	unsigned n = s.u32PackCount ? s.u32PackCount : 1;
	if (n > 8)
		n = 8;
	int flags = jpeg ? 2 : 0;
	size_t total = 0;
	for (unsigned i = 0; i < n; i++) {
		if (!jpeg && (packs[i].DataType.enH264EType == H264E_NALU_IDRSLICE ||
		              packs[i].DataType.enH264EType == H264E_NALU_ISLICE))
			flags |= 1;
		total += packs[i].u32Len;
	}
	static int dbg = 0;
	if (dbg < 4) {
		fprintf(stderr, "camstream: pkt cam %d packs %u len %u off %u type %d\n", c, n, packs[0].u32Len,
		        packs[0].u32Offset, (int)packs[0].DataType.enH264EType);
		dbg++;
	}
	if (n == 1) {
		/* Handle2VirAddr(pMbBlk) already points at the start of the frame (u32Offset is informational only) */
		void *p = RK_MPI_MB_Handle2VirAddr(packs[0].pMbBlk);
		if (p && packs[0].u32Len)
			emit(c, flags, p, packs[0].u32Len);
	} else if (total && total < (4u << 20)) {
		uint8_t *buf = malloc(total), *w = buf;
		for (unsigned i = 0; buf && i < n; i++) {
			void *p = RK_MPI_MB_Handle2VirAddr(packs[i].pMbBlk);
			if (p) {
				memcpy(w, p, packs[i].u32Len);
				w += packs[i].u32Len;
			}
		}
		if (buf)
			emit(c, flags, buf, (uint32_t)(w - buf));
		free(buf);
		g_cam[c].multi++;
	}
	if (!jpeg) {
		g_cam[c].frames++;
		g_cam[c].bytes += total;
		if (flags & 1)
			g_cam[c].keys++;
	}
	RK_MPI_VENC_ReleaseStream(chn, &s);
	return 0;
}

static void *stat_thread(void *arg) {
	(void)arg;
	for (;;) {
		sleep(5);
		for (int c = 0; c < NCAM; c++) {
			cam_t *k = &g_cam[c];
			if (!k->live)
				continue;
			fprintf(stderr, "camstream: stat cam %d %dx%d frames %u keys %u kB %llu getstream_err %u multipack %u\n", c,
			        k->w, k->h, k->frames, k->keys, k->bytes / 1024, k->errs, k->multi);
			k->frames = k->keys = k->errs = k->multi = 0;
			k->bytes = 0;
		}
	}
	return NULL;
}

static void *live_thread(void *arg) {
	int c = (int)(intptr_t)arg;
	while (g_cam[c].thr_run)
		pull(c, CHN_H264(c), 200, 0);
	return NULL;
}

static void cam_stop(int c) {
	cam_t *k = &g_cam[c];
	if (!k->live)
		return;
	k->thr_run = 0;
	pthread_join(k->thr, NULL);
	RK_MPI_VENC_StopRecvFrame(CHN_H264(c));
	bind_vi_venc(c, CHN_H264(c), 0);
	RK_MPI_VENC_DestroyChn(CHN_H264(c));
	isp_down(c);
	vi_down(c);
	k->live = 0;
	fprintf(stderr, "camstream: cam %d stopped\n", c);
}

static int cam_start(int c, int w, int h, int fps, int kbps) {
	cam_t *k = &g_cam[c];
	cam_stop(c);
	w &= ~15; h &= ~1; /* alignment */
	if (w < 160) w = 160;
	if (h < 90) h = 90;
	if (fps < 1) fps = 1;
	if (fps > 30) fps = 30;
	if (kbps < 32) kbps = 32;
	if (isp_up(c) || vi_up(c, w, h))
		return -1;
#ifdef RKAIQ
	SAMPLE_COMM_ISP_SetFrameRate(k->dev, fps);
#endif
	if (venc_h264(c, w, h, fps, kbps)) {
		fprintf(stderr, "camstream: VENC h264 cam %d failed\n", c);
		isp_down(c);
		vi_down(c);
		return -1;
	}
	int br = bind_vi_venc(c, CHN_H264(c), 1);
	if (br)
		fprintf(stderr, "camstream: bind VI->VENC cam %d ret %#x\n", c, br);
	k->frames = k->keys = k->errs = k->multi = 0;
	k->bytes = 0;
	k->thr_run = 1;
	k->live = 1;
	pthread_create(&k->thr, NULL, live_thread, (void *)(intptr_t)c);
	fprintf(stderr, "camstream: cam %d live %dx%d@%d %dkbps\n", c, w, h, fps, kbps);
	return 0;
}

static void cam_snap(int c, int w, int h, int q) {
	cam_t *k = &g_cam[c];
	int temp_vi = 0;
	if (k->live) { /* reuse the running VI channel (same resolution as live) */
		w = k->w;
		h = k->h;
	} else {
		w &= ~15; h &= ~1;
		if (isp_up(c) || vi_up(c, w, h))
			return;
		temp_vi = 1;
	}
	if (venc_jpeg(c, w, h, q)) {
		fprintf(stderr, "camstream: VENC jpeg cam %d failed\n", c);
		if (temp_vi) {
			isp_down(c);
			vi_down(c);
		}
		return;
	}
	bind_vi_venc(c, CHN_JPEG(c), 1);
	if (temp_vi)
		usleep(1200 * 1000); /* let AE/AWB settle, otherwise the first frame is dark */
	VENC_RECV_PIC_PARAM_S r = {.s32RecvPicNum = 1};
	RK_MPI_VENC_StartRecvFrame(CHN_JPEG(c), &r);
	if (pull(c, CHN_JPEG(c), 3000, 1))
		fprintf(stderr, "camstream: snapshot cam %d timeout\n", c);
	RK_MPI_VENC_StopRecvFrame(CHN_JPEG(c));
	bind_vi_venc(c, CHN_JPEG(c), 0);
	RK_MPI_VENC_DestroyChn(CHN_JPEG(c));
	if (temp_vi) {
		isp_down(c);
		vi_down(c);
	}
}

static void shutdown_all(void) {
	audio_mic_stop();
	audio_spk_stop();
	for (int c = 0; c < NCAM; c++)
		cam_stop(c);
#ifdef RKAIQ
	for (int c = 0; c < NCAM; c++)
		isp_down(c);
#endif
	RK_MPI_SYS_Exit();
}

/* ---- camera command queue (slow operations run outside the stdin reader) ---- */
#define CMDQ 16
static char g_cmdq[CMDQ][128];
static int g_cq_r, g_cq_w, g_cq_n;
static pthread_mutex_t g_cq_lock = PTHREAD_MUTEX_INITIALIZER;
static pthread_cond_t g_cq_cond = PTHREAD_COND_INITIALIZER;

static void cmd_push(const char *l) {
	pthread_mutex_lock(&g_cq_lock);
	if (g_cq_n < CMDQ) {
		snprintf(g_cmdq[g_cq_w], 128, "%s", l);
		g_cq_w = (g_cq_w + 1) % CMDQ;
		g_cq_n++;
		pthread_cond_signal(&g_cq_cond);
	}
	pthread_mutex_unlock(&g_cq_lock);
}

static void *cmd_worker(void *arg) {
	(void)arg;
	for (;;) {
		char line[128];
		pthread_mutex_lock(&g_cq_lock);
		while (!g_cq_n)
			pthread_cond_wait(&g_cq_cond, &g_cq_lock);
		snprintf(line, sizeof(line), "%s", g_cmdq[g_cq_r]);
		g_cq_r = (g_cq_r + 1) % CMDQ;
		g_cq_n--;
		pthread_mutex_unlock(&g_cq_lock);
		char cmd[16] = {0};
		int c = -1, a = 0, b = 0, d = 0, e = 0;
		sscanf(line, "%15s %d %d %d %d %d", cmd, &c, &a, &b, &d, &e);
		pthread_mutex_lock(&g_lock);
		if (!strcmp(cmd, "start"))
			cam_start(c, a, b, d, e);
		else if (!strcmp(cmd, "stop"))
			cam_stop(c);
		else if (!strcmp(cmd, "idr")) {
			if (g_cam[c].live)
				RK_MPI_VENC_RequestIDR(CHN_H264(c), RK_TRUE);
		} else if (!strcmp(cmd, "snap"))
			cam_snap(c, a ? a : 1280, b ? b : 720, d ? d : 70);
		pthread_mutex_unlock(&g_lock);
	}
	return NULL;
}

static void on_sig(int s) {
	(void)s;
	/* the main loop handles the clean shutdown - just close stdin */
	close(0);
}

int main(void) {
	g_outfd = dup(1);
	dup2(2, 1); /* printf from libraries -> stderr (log) */
	setvbuf(stdout, NULL, _IONBF, 0);
	signal(SIGPIPE, SIG_IGN);
	signal(SIGTERM, on_sig);
	signal(SIGINT, on_sig);
	clock_gettime(CLOCK_MONOTONIC, &g_t0);
	if (getenv("CAMSTREAM_IQ"))
		g_iq = getenv("CAMSTREAM_IQ");
	for (int c = 0; c < NCAM; c++) {
		char n[32];
		snprintf(n, sizeof(n), "CAMSTREAM_DEV%d", c);
		g_cam[c].dev = getenv(n) ? atoi(getenv(n)) : c;
	}
	if (RK_MPI_SYS_Init() != RK_SUCCESS) {
		fprintf(stderr, "camstream: RK_MPI_SYS_Init failed\n");
		return 1;
	}
	pthread_t st;
	pthread_create(&st, NULL, stat_thread, NULL);
	pthread_t cw;
	pthread_create(&cw, NULL, cmd_worker, NULL);
	audio_init(emit);
	char line[128];
	while (fgets(line, sizeof(line), stdin)) {
		char cmd[16] = {0};
		int c = -1, a = 0, b = 0, d = 0, e = 0;
		if (sscanf(line, "%15s %d %d %d %d %d", cmd, &c, &a, &b, &d, &e) < 1)
			continue;
		if (!strcmp(cmd, "quit"))
			break;
		/* --- audio: handled immediately so slow camera operations never block it --- */
		if (!strcmp(cmd, "aud")) { /* aud <len>\n + <len> bytes of Opus */
			unsigned char buf[2048];
			if (c <= 0 || c > (int)sizeof(buf) || fread(buf, 1, c, stdin) != (size_t)c)
				break;
			audio_spk_packet(buf, c);
			continue;
		}
		if (!strcmp(cmd, "spk")) { /* spk <on 0/1> <volume> */
			if (c)
				audio_spk_start(a);
			else
				audio_spk_stop();
			continue;
		}
		if (!strcmp(cmd, "mic")) { /* mic <on 0/1> <volume> <kbps> */
			if (c)
				audio_mic_start(a, b);
			else
				audio_mic_stop();
			continue;
		}
		if (!strcmp(cmd, "spkvol")) {
			audio_spk_volume(c);
			continue;
		}
		if (!strcmp(cmd, "micvol")) {
			audio_mic_volume(c);
			continue;
		}
		if (c < 0 || c >= NCAM)
			continue;
		cmd_push(line);
	}
	shutdown_all();
	fprintf(stderr, "camstream: bye\n");
	return 0;
}
