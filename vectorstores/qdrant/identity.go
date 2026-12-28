package qdrant

import (
	"fmt"
	"strconv"

	"github.com/google/uuid"
	sdkqdrant "github.com/qdrant/go-client/qdrant"
)

func parsePointID(id string) (*sdkqdrant.PointId, error) {
	if number, err := strconv.ParseUint(id, 10, 64); err == nil && strconv.FormatUint(number, 10) == id {
		return sdkqdrant.NewIDNum(number), nil
	}
	if !isCanonicalUUID(id) {
		return nil, fmt.Errorf("%w %q: must be a canonical uint64 or lowercase hyphenated UUID", ErrInvalidPointID, id)
	}
	return sdkqdrant.NewIDUUID(id), nil
}

// Qdrant treats every spelling of a UUID as the same point.
func isCanonicalUUID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

func formatPointID(id *sdkqdrant.PointId) (string, error) {
	if id == nil {
		return "", fmt.Errorf("%w: query result has no point ID", ErrInvalidPointID)
	}
	switch value := id.GetPointIdOptions().(type) {
	case *sdkqdrant.PointId_Num:
		return strconv.FormatUint(value.Num, 10), nil
	case *sdkqdrant.PointId_Uuid:
		if !isCanonicalUUID(value.Uuid) {
			return "", fmt.Errorf("%w %q: query result UUID must be lowercase and hyphenated", ErrInvalidPointID, value.Uuid)
		}
		return value.Uuid, nil
	default:
		return "", fmt.Errorf("%w: query result uses an unsupported point ID", ErrInvalidPointID)
	}
}
