package bedrock

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/types"

	"github.com/Tangerg/scope/core/media"
)

const (
	mediaSubtypeJPG       = "jpg"
	mediaSubtypeXM4A      = "x-m4a"
	mediaSubtypeQuickTime = "quicktime"
	mediaSubtype3GPP      = "3gpp"
	documentMIMEPDF       = "application/pdf"
	documentMIMECSV       = "text/csv"
	documentMIMEWord      = "application/msword"
	documentMIMEWordXML   = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	documentMIMEExcel     = "application/vnd.ms-excel"
	documentMIMEExcelXML  = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	documentMIMEHTML      = "text/html"
	documentMIMEText      = "text/plain"
	documentMIMEMarkdown  = "text/markdown"
)

func mediaToBlock(value *media.Media) (types.ContentBlock, error) {
	if value == nil {
		return nil, errors.New("nil media")
	}
	if err := value.RequireMIME(); err != nil {
		return nil, err
	}
	data, object, err := bedrockSource(value)
	if err != nil {
		return nil, err
	}
	mediaType := value.Type()
	switch mediaType.TopLevel() {
	case media.TopLevelImage:
		block := types.ImageBlock{Format: bedrockImageFormat(mediaType.Subtype()), Source: &types.ImageSourceMemberBytes{Value: data}}
		if object != nil {
			block.Source = &types.ImageSourceMemberS3Location{Value: *object}
		}
		return &types.ContentBlockMemberImage{Value: block}, nil
	case media.TopLevelAudio:
		block := types.AudioBlock{Format: bedrockAudioFormat(mediaType.Subtype()), Source: &types.AudioSourceMemberBytes{Value: data}}
		if object != nil {
			block.Source = &types.AudioSourceMemberS3Location{Value: *object}
		}
		return &types.ContentBlockMemberAudio{Value: block}, nil
	case media.TopLevelVideo:
		block := types.VideoBlock{Format: bedrockVideoFormat(mediaType.Subtype()), Source: &types.VideoSourceMemberBytes{Value: data}}
		if object != nil {
			block.Source = &types.VideoSourceMemberS3Location{Value: *object}
		}
		return &types.ContentBlockMemberVideo{Value: block}, nil
	default:
		format, ok := bedrockDocumentFormat(mediaType)
		if !ok {
			return nil, fmt.Errorf("unsupported Bedrock document MIME %q", value.MIME)
		}
		block := types.DocumentBlock{Format: format, Name: aws.String(bedrockDocumentName(value.Name)), Source: &types.DocumentSourceMemberBytes{Value: data}}
		if object != nil {
			block.Source = &types.DocumentSourceMemberS3Location{Value: *object}
		}
		return &types.ContentBlockMemberDocument{Value: block}, nil
	}
}

func bedrockSource(value *media.Media) ([]byte, *types.S3Location, error) {
	if value.Source.Kind == media.SourceBytes {
		data, err := value.Bytes()
		return data, nil, err
	}
	object, err := bedrockS3Location(value)
	if err != nil {
		return nil, nil, err
	}
	return nil, &object, nil
}

func bedrockS3Location(value *media.Media) (types.S3Location, error) {
	var location string
	var err error
	switch value.Source.Kind {
	case media.SourceURI:
		location, err = value.URI()
	case media.SourceReference:
		location, err = value.Reference()
	default:
		return types.S3Location{}, fmt.Errorf("bedrock media source %q is unsupported; use bytes or an s3:// URI", value.Source.Kind)
	}
	if err != nil {
		return types.S3Location{}, err
	}
	if !strings.HasPrefix(location, "s3://") || len(strings.TrimPrefix(location, "s3://")) == 0 {
		return types.S3Location{}, fmt.Errorf("bedrock media URI %q must use s3://", location)
	}
	return types.S3Location{Uri: aws.String(location)}, nil
}

// Bedrock requires a name and allows no dot in it.
func bedrockDocumentName(name string) string {
	return cmp.Or(strings.TrimSuffix(name, path.Ext(name)), "document")
}

func bedrockImageFormat(subtype string) types.ImageFormat {
	if subtype == mediaSubtypeJPG {
		return types.ImageFormatJpeg
	}
	return types.ImageFormat(subtype)
}

func bedrockAudioFormat(subtype string) types.AudioFormat {
	if subtype == mediaSubtypeXM4A {
		return types.AudioFormatM4a
	}
	return types.AudioFormat(subtype)
}

func bedrockVideoFormat(subtype string) types.VideoFormat {
	switch subtype {
	case mediaSubtypeQuickTime:
		return types.VideoFormatMov
	case mediaSubtype3GPP:
		return types.VideoFormatThreeGp
	default:
		return types.VideoFormat(subtype)
	}
}

func bedrockDocumentFormat(mediaType media.Type) (types.DocumentFormat, bool) {
	switch mediaType {
	case documentMIMEPDF:
		return types.DocumentFormatPdf, true
	case documentMIMECSV:
		return types.DocumentFormatCsv, true
	case documentMIMEWord:
		return types.DocumentFormatDoc, true
	case documentMIMEWordXML:
		return types.DocumentFormatDocx, true
	case documentMIMEExcel:
		return types.DocumentFormatXls, true
	case documentMIMEExcelXML:
		return types.DocumentFormatXlsx, true
	case documentMIMEHTML:
		return types.DocumentFormatHtml, true
	case documentMIMEText:
		return types.DocumentFormatTxt, true
	case documentMIMEMarkdown:
		return types.DocumentFormatMd, true
	default:
		return "", false
	}
}
