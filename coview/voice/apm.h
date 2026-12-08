// A C face for WebRTC's AudioProcessing module (webrtc-audio-processing), which is C++.
#ifndef COVIEW_APM_H
#define COVIEW_APM_H

#include <stdint.h>

#ifdef __cplusplus
extern "C" {
#endif

typedef struct coview_apm coview_apm;

typedef struct {
	int voice;      // the last capture frame held speech: -1 unknown, 0 no, 1 yes
	double erle;    // echo return loss enhancement, dB; -1 unknown
	int delay_ms;   // the echo delay the canceller found; -1 unknown
	double echo;    // residual echo likelihood, 0-1; -1 unknown
} coview_apm_stats;

// coview_apm_new makes a processor for 10 ms mono frames at rate (48000): echo cancelling,
// noise suppression at ns_level (0 off, 1-4 low to very high), adaptive gain if agc.
coview_apm *coview_apm_new(int rate, int ns_level, int agc);
void coview_apm_free(coview_apm *a);
// coview_apm_render gives it 10 ms of what the speakers play, the echo to cancel.
int coview_apm_render(coview_apm *a, const int16_t *frame);
// coview_apm_capture cleans 10 ms of the microphone in place. delay_ms is how long the
// sound takes from render to capture, as far as the caller knows (0 if not).
int coview_apm_capture(coview_apm *a, int16_t *frame, int delay_ms);
coview_apm_stats coview_apm_get_stats(coview_apm *a);

#ifdef __cplusplus
}
#endif

#endif
