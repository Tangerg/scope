package cohere

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"strconv"

	"github.com/Tangerg/scope/core/metadata"
)

// maxDoubleCount is the largest integer a double cannot confuse with a neighbor.
const maxDoubleCount = 1<<53 - 1

// usageCount reads one usage number. Cohere declares them as doubles, so an
// integral count may arrive as 12.0. Integer syntax keeps every int64 exact;
// any other notation is admitted only while a double still counts exactly.
type usageCount int64

func (u *usageCount) UnmarshalJSON(data []byte) error {
	if count, err := strconv.ParseInt(string(data), 10, 64); err == nil && count >= 0 {
		*u = usageCount(count)
		return nil
	}
	var number float64
	if err := jsonv2.Unmarshal(data, &number); err != nil {
		return err
	}
	if number < 0 || number > maxDoubleCount || number != math.Trunc(number) {
		return errors.New("cohere: usage counts must be nonnegative integers")
	}
	*u = usageCount(number)
	return nil
}

type responseMeta struct {
	BilledUnits struct {
		InputTokens *usageCount `json:"input_tokens"`
		SearchUnits *usageCount `json:"search_units"`
	} `json:"billed_units"`
	Tokens struct {
		InputTokens *usageCount `json:"input_tokens"`
	} `json:"tokens"`
}

func (r responseMeta) metadata() (metadata.Map, error) {
	var extra metadata.Map
	if r.BilledUnits.InputTokens != nil {
		if err := extra.Set(BilledInputTokensMetadataKey, int64(*r.BilledUnits.InputTokens)); err != nil {
			return metadata.Map{}, err
		}
	}
	if r.BilledUnits.SearchUnits != nil {
		if err := extra.Set(RerankSearchUnitsMetadataKey, int64(*r.BilledUnits.SearchUnits)); err != nil {
			return metadata.Map{}, err
		}
	}
	return extra, nil
}
