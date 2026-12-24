package openai

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"mime/multipart"
	"net/textproto"
	"slices"
	"strconv"
	"strings"

	openaisdk "github.com/openai/openai-go/v4"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/transcription"
)

const (
	audioFieldModel          = "model"
	audioFieldFile           = "file"
	audioFieldLanguage       = "language"
	audioFieldLanguages      = "languages"
	audioFieldResponseFormat = "response_format"
	audioFieldStream         = "stream"
)

// audioForm is the multipart body of an audio request. The SDK cannot write it:
// of the fields that it does not know, it sends only strings.
type audioForm struct {
	fields   []audioFormField
	fileName string
	mimeType string
	audio    []byte
}

type audioFormField struct{ name, value string }

func newAudioForm(options transcription.Options, key string, coreFields ...metadata.CoreField) (*audioForm, error) {
	native, _, err := options.Extensions.Decode[metadata.Map](key)
	if err != nil {
		return nil, err
	}
	coreFields = append(coreFields,
		metadata.CoreField{Name: audioFieldModel, Value: options.Model},
		metadata.CoreField{Name: audioFieldFile},
		metadata.CoreField{Name: audioFieldStream},
	)
	if err = native.SetCoreFields(coreFields...); err != nil {
		return nil, fmt.Errorf("openai: extension %q: %w", key, err)
	}
	fields, err := native.Values()
	if err != nil {
		return nil, fmt.Errorf("openai: extension %q: %w", key, err)
	}
	switch format := fields[audioFieldResponseFormat]; format {
	case string(openaisdk.AudioResponseFormatText), string(openaisdk.AudioResponseFormatSRT), string(openaisdk.AudioResponseFormatVTT):
		return nil, fmt.Errorf("openai: extension %q: the response format %q is plain text; only JSON can be decoded", key, format)
	}
	form := &audioForm{}
	if err := form.addMembers(fields, "", ""); err != nil {
		return nil, fmt.Errorf("openai: extension %q: %w", key, err)
	}
	return form, nil
}

func (a *audioForm) addMembers(object map[string]any, before, after string) error {
	for _, name := range slices.Sorted(maps.Keys(object)) {
		if name == "" || strings.ContainsAny(name, "[]") {
			return fmt.Errorf("field %q: a multipart form cannot hold a name that is empty or has brackets", name)
		}
		if err := a.add(before+name+after, object[name]); err != nil {
			return fmt.Errorf("field %q: %w", name, err)
		}
	}
	return nil
}

func (a *audioForm) add(name string, value any) error {
	switch value := value.(type) {
	case string:
		a.fields = append(a.fields, audioFormField{name: name, value: value})
	case json.Number:
		a.fields = append(a.fields, audioFormField{name: name, value: value.String()})
	case bool:
		a.fields = append(a.fields, audioFormField{name: name, value: strconv.FormatBool(value)})
	case []any:
		if len(value) == 0 {
			return errors.New("a multipart form cannot hold an empty array")
		}
		for _, element := range value {
			if err := a.add(name+"[]", element); err != nil {
				return err
			}
		}
	case map[string]any:
		if len(value) == 0 {
			return errors.New("a multipart form cannot hold an empty object")
		}
		return a.addMembers(value, name+"[", "]")
	default:
		return errors.New("a multipart form cannot hold null")
	}
	return nil
}

func (a *audioForm) attach(audio *media.Media) error {
	data, err := audio.Bytes()
	if err != nil {
		return err
	}
	a.fileName = cmp.Or(audio.Name, unnamedAudioFilePrefix+audioFormat(audio.Type()))
	a.mimeType = audio.MIME
	a.audio = data
	return nil
}

// MarshalMultipart is how the SDK asks a request for its body.
func (a *audioForm) MarshalMultipart() ([]byte, string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for _, field := range a.fields {
		if err := writer.WriteField(field.name, field.value); err != nil {
			return nil, "", err
		}
	}
	part, err := writer.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {multipart.FileContentDisposition(audioFieldFile, a.fileName)},
		"Content-Type":        {a.mimeType},
	})
	if err != nil {
		return nil, "", err
	}
	if _, err := part.Write(a.audio); err != nil {
		return nil, "", err
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}
