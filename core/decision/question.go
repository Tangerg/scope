package decision

import (
	"encoding/json/jsontext"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Question sets exactly one of Predicate, Choice, and Score. Its name is unique
// in the request.
type Question struct {
	Name         string             `json:"name"`
	Instructions string             `json:"instructions,omitzero"`
	Predicate    *PredicateQuestion `json:"predicate,omitzero"`
	Choice       *ChoiceQuestion    `json:"choice,omitzero"`
	Score        *ScoreQuestion     `json:"score,omitzero"`
}

// PredicateQuestion optionally describes what each outcome means.
type PredicateQuestion struct {
	Yes string `json:"yes,omitzero"`
	No  string `json:"no,omitzero"`
}

type ChoiceQuestion struct {
	// Options maps each label to its description, which may be empty.
	Options map[string]string `json:"options"`
}

type ScoreQuestion struct {
	// Levels describes the rubric from the lowest level, index zero, upward.
	Levels []string `json:"levels"`
}

func (q Question) Clone() Question {
	if q.Predicate != nil {
		q.Predicate = new(*q.Predicate)
	}
	if q.Choice != nil {
		q.Choice = &ChoiceQuestion{Options: maps.Clone(q.Choice.Options)}
	}
	if q.Score != nil {
		q.Score = &ScoreQuestion{Levels: slices.Clone(q.Score.Levels)}
	}
	return q
}

func (q Question) Validate() error {
	if !validName(q.Name) {
		return fmt.Errorf("%w: question name must be nonempty, trimmed UTF-8", ErrInvalidRequest)
	}
	if !utf8.ValidString(q.Instructions) {
		return fmt.Errorf("%w: question instructions must be valid UTF-8", ErrInvalidRequest)
	}
	if !exactlyOne(q.Predicate != nil, q.Choice != nil, q.Score != nil) {
		return fmt.Errorf("%w: question requires exactly one variant", ErrInvalidRequest)
	}
	switch {
	case q.Predicate != nil:
		if !utf8.ValidString(q.Predicate.Yes) || !utf8.ValidString(q.Predicate.No) {
			return fmt.Errorf("%w: predicate descriptions must be valid UTF-8", ErrInvalidRequest)
		}
		if strings.TrimSpace(q.Instructions) == "" && strings.TrimSpace(q.Predicate.Yes) == "" && strings.TrimSpace(q.Predicate.No) == "" {
			return fmt.Errorf("%w: predicate requires instructions or an outcome description", ErrInvalidRequest)
		}
	case q.Choice != nil:
		if len(q.Choice.Options) == 0 {
			return fmt.Errorf("%w: choice requires at least one option", ErrInvalidRequest)
		}
		for label, description := range q.Choice.Options {
			if !validName(label) || !utf8.ValidString(description) {
				return fmt.Errorf("%w: choice requires valid UTF-8 option labels and descriptions", ErrInvalidRequest)
			}
		}
	case q.Score != nil:
		if len(q.Score.Levels) == 0 {
			return fmt.Errorf("%w: score requires at least one level", ErrInvalidRequest)
		}
		for i, level := range q.Score.Levels {
			if !utf8.ValidString(level) {
				return fmt.Errorf("%w: score level %d must be valid UTF-8", ErrInvalidRequest, i)
			}
		}
	}
	return nil
}

func (q *Question) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := q.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, (*wireQuestion)(q))
}

func (q *Question) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireQuestion)(q), ErrInvalidRequest, "question", func(candidate *wireQuestion) error {
		return Question(*candidate).Validate()
	})
}

type wireQuestion Question

func (Question) JSONSchemaModel() any { return wireQuestion{} }
