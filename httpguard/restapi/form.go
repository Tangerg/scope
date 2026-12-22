package restapi

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/textproto"
)

// maximumPartOverheadBytes bounds the boundary and headers of an ordinary part.
// It only sizes the buffer.
const maximumPartOverheadBytes = 256

// Form is a multipart/form-data request body. Its fields are sent in order.
type Form []FormField

// FormField is one part of a [Form]. FileName makes it a file upload.
type FormField struct {
	Name        string
	FileName    string
	ContentType string
	Data        []byte
}

// Text appends a plain text field.
func (f *Form) Text(name, value string) {
	*f = append(*f, FormField{Name: name, Data: []byte(value)})
}

// encode returns the body in one allocation, because an upload is usually far
// larger than everything around it, and the content type naming its boundary.
func (f Form) encode() ([]byte, string, error) {
	size := maximumPartOverheadBytes
	for _, field := range f {
		size += len(field.Data) + maximumPartOverheadBytes
	}
	var body bytes.Buffer
	body.Grow(size)
	writer := multipart.NewWriter(&body)
	for _, field := range f {
		part, err := writer.CreatePart(field.header())
		if err == nil {
			_, err = part.Write(field.Data)
		}
		if err != nil {
			return nil, "", fmt.Errorf("form field %q: %w", field.Name, err)
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return body.Bytes(), writer.FormDataContentType(), nil
}

func (f FormField) header() textproto.MIMEHeader {
	disposition := fmt.Sprintf("form-data; name=%q", f.Name)
	if f.FileName != "" {
		disposition = multipart.FileContentDisposition(f.Name, f.FileName)
	}
	header := textproto.MIMEHeader{"Content-Disposition": {disposition}}
	if f.ContentType != "" {
		header.Set(headerContentType, f.ContentType)
	}
	return header
}
