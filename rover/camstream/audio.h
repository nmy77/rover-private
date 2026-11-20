#ifndef ROVER_AUDIO_H
#define ROVER_AUDIO_H
#include <stdint.h>
void audio_init(void (*emit)(int cam, int flags, const void *data, uint32_t len));
int audio_mic_start(int volume, int kbps);
void audio_mic_stop(void);
void audio_mic_volume(int v);
int audio_spk_start(int volume);
void audio_spk_stop(void);
void audio_spk_volume(int v);
void audio_spk_packet(const unsigned char *data, int len);
int audio_active(void);
#endif
