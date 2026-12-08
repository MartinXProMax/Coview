#include "apm.h"

#include <modules/audio_processing/include/audio_processing.h>

struct coview_apm {
	webrtc::AudioProcessing *apm;
	webrtc::StreamConfig stream;
};

extern "C" coview_apm *coview_apm_new(int rate, int ns_level, int agc) {
	webrtc::AudioProcessing *apm = webrtc::AudioProcessingBuilder().Create();
	if (!apm) {
		return nullptr;
	}
	webrtc::AudioProcessing::Config c;
	c.high_pass_filter.enabled = true;
	c.echo_canceller.enabled = true;
	c.echo_canceller.mobile_mode = false;
	c.noise_suppression.enabled = ns_level > 0;
	switch (ns_level) {
	case 1: c.noise_suppression.level = webrtc::AudioProcessing::Config::NoiseSuppression::kLow; break;
	case 2: c.noise_suppression.level = webrtc::AudioProcessing::Config::NoiseSuppression::kModerate; break;
	case 3: c.noise_suppression.level = webrtc::AudioProcessing::Config::NoiseSuppression::kHigh; break;
	default: c.noise_suppression.level = webrtc::AudioProcessing::Config::NoiseSuppression::kVeryHigh; break;
	}
	c.gain_controller2.enabled = agc != 0;
	c.gain_controller2.adaptive_digital.enabled = agc != 0;
	c.voice_detection.enabled = true;
	apm->ApplyConfig(c);
	apm->Initialize();
	return new coview_apm{apm, webrtc::StreamConfig(rate, 1)};
}

extern "C" void coview_apm_free(coview_apm *a) {
	if (a) {
		delete a->apm;
		delete a;
	}
}

extern "C" int coview_apm_render(coview_apm *a, const int16_t *frame) {
	int16_t out[480 * 4];
	return a->apm->ProcessReverseStream(frame, a->stream, a->stream, out);
}

extern "C" int coview_apm_capture(coview_apm *a, int16_t *frame, int delay_ms) {
	a->apm->set_stream_delay_ms(delay_ms);
	return a->apm->ProcessStream(frame, a->stream, a->stream, frame);
}

extern "C" coview_apm_stats coview_apm_get_stats(coview_apm *a) {
	webrtc::AudioProcessingStats s = a->apm->GetStatistics();
	coview_apm_stats out;
	out.voice = s.voice_detected ? (*s.voice_detected ? 1 : 0) : -1;
	out.erle = s.echo_return_loss_enhancement ? *s.echo_return_loss_enhancement : -1;
	out.delay_ms = s.delay_ms ? *s.delay_ms : -1;
	out.echo = s.residual_echo_likelihood ? *s.residual_echo_likelihood : -1;
	return out;
}
