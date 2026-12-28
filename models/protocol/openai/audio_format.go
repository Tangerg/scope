package openai

import (
	"strings"

	sdkopenai "github.com/openai/openai-go/v4"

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
	case string(sdkopenai.ChatCompletionAudioParamFormatWAV):
		return audioMIMEWAV
	case string(sdkopenai.ChatCompletionAudioParamFormatMP3):
		return audioMIMEMPEG
	case string(sdkopenai.ChatCompletionAudioParamFormatFLAC):
		return audioMIMEFLAC
	case string(sdkopenai.ChatCompletionAudioParamFormatOpus):
		return audioMIMEOpus
	case string(sdkopenai.ChatCompletionAudioParamFormatAAC):
		return audioMIMEAAC
	case string(sdkopenai.ChatCompletionAudioParamFormatPcm16):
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
		return string(sdkopenai.ChatCompletionAudioParamFormatMP3)
	case audioSubtypeWave, audioSubtypeVendorWave:
		return string(sdkopenai.ChatCompletionAudioParamFormatWAV)
	default:
		return subtype
	}
}

const unnamedAudioFilePrefix = "audio."
