package openai

import (
	"strings"

	openaisdk "github.com/openai/openai-go/v4"

	"github.com/Tangerg/scope/core/media"
)

const (
	audioMIMEWAV    = "audio/wav"
	audioMIMEMPEG   = "audio/mpeg"
	audioMIMEFLAC   = "audio/flac"
	audioMIMEOpus   = "audio/opus"
	audioMIMEAAC    = "audio/aac"
	audioMIMEL16    = "audio/L16"
	audioMIMEBinary = "audio/octet-stream"
)

func audioMIME(format string) string {
	switch format {
	case string(openaisdk.ChatCompletionAudioParamFormatWAV):
		return audioMIMEWAV
	case string(openaisdk.ChatCompletionAudioParamFormatMP3):
		return audioMIMEMPEG
	case string(openaisdk.ChatCompletionAudioParamFormatFLAC):
		return audioMIMEFLAC
	case string(openaisdk.ChatCompletionAudioParamFormatOpus):
		return audioMIMEOpus
	case string(openaisdk.ChatCompletionAudioParamFormatAAC):
		return audioMIMEAAC
	case string(openaisdk.ChatCompletionAudioParamFormatPcm16):
		return audioMIMEL16
	default:
		return audioMIMEBinary
	}
}

const (
	unregisteredSubtypePrefix = "x-"
	audioSubtypeMPEG          = "mpeg"
	audioSubtypeWave          = "wave"
	audioSubtypeVendorWave    = "vnd.wave"
)

// OpenAI names an input format by its file extension, which is the subtype
// except for MPEG and WAVE audio.
func audioFormat(mediaType media.Type) string {
	switch subtype := strings.TrimPrefix(mediaType.Subtype(), unregisteredSubtypePrefix); subtype {
	case audioSubtypeMPEG:
		return string(openaisdk.ChatCompletionAudioParamFormatMP3)
	case audioSubtypeWave, audioSubtypeVendorWave:
		return string(openaisdk.ChatCompletionAudioParamFormatWAV)
	default:
		return subtype
	}
}

const unnamedAudioFilePrefix = "audio."
