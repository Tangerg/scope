package eval

import (
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

type MetricName string

const MetricNameComposite MetricName = "composite"

const metricConfigurationKey = "configuration"

// Direction states whether a high or a low measurement is good. It does not
// apply to a [Score].
type Direction string

const (
	DirectionUnspecified    Direction = ""
	DirectionHigherIsBetter Direction = "higher_is_better"
	DirectionLowerIsBetter  Direction = "lower_is_better"
)

func (d Direction) Validate() error {
	switch d {
	case DirectionUnspecified, DirectionHigherIsBetter, DirectionLowerIsBetter:
		return nil
	default:
		return fmt.Errorf("%w: unsupported direction %q", ErrInvalidMetric, d)
	}
}

// Metric identifies what an evaluator calculates. Reports are compared only if
// their metrics are equal. Parameters holds what the result depends on, but not
// the rule of a [Decision]. Unit and Direction describe a raw measurement, not
// a [Score].
type Metric struct {
	namespace  string
	name       MetricName
	unit       string
	direction  Direction
	parameters metadata.Map
}

type MetricConfig struct {
	Namespace  string
	Name       MetricName
	Unit       string
	Direction  Direction
	Parameters metadata.Map
}

// NewMetric copies the parameters. The order of JSON object members and the
// escaping of strings do not matter in a comparison, but the spelling of a
// number does.
func NewMetric(config MetricConfig) (Metric, error) {
	metric := Metric{
		namespace:  config.Namespace,
		name:       config.Name,
		unit:       config.Unit,
		direction:  config.Direction,
		parameters: config.Parameters.Clone(),
	}
	if err := metric.wellFormed(); err != nil {
		return Metric{}, err
	}
	for key := range metric.parameters.Keys() {
		value := jsontext.Value(metric.parameters.Raw(key))
		if err := value.Format(jsontext.ReorderRawObjects(true)); err != nil {
			return Metric{}, fmt.Errorf("%w: parameter %q: %w", ErrInvalidMetric, key, err)
		}
		if err := metric.parameters.Set(key, value); err != nil {
			return Metric{}, fmt.Errorf("%w: %w", ErrInvalidMetric, err)
		}
	}
	return metric, nil
}

func (m Metric) Namespace() string        { return m.namespace }
func (m Metric) Name() MetricName         { return m.name }
func (m Metric) Unit() string             { return m.unit }
func (m Metric) Direction() Direction     { return m.direction }
func (m Metric) Parameters() metadata.Map { return m.parameters.Clone() }

func (m Metric) String() string {
	return qualifiedName(m.namespace, string(m.name))
}

// Validate returns an error only for the zero value.
func (m Metric) Validate() error {
	if m.name == "" {
		return fmt.Errorf("%w: zero metric", ErrInvalidMetric)
	}
	return nil
}

func (m Metric) wellFormed() error {
	if err := validateMetricPart("namespace", m.namespace, true); err != nil {
		return err
	}
	if err := validateMetricPart("name", string(m.name), false); err != nil {
		return err
	}
	if m.unit != strings.TrimSpace(m.unit) {
		return fmt.Errorf("%w: unit must not contain surrounding whitespace", ErrInvalidMetric)
	}
	if !utf8.ValidString(m.unit) {
		return fmt.Errorf("%w: unit must be valid UTF-8", ErrInvalidMetric)
	}
	if err := m.direction.Validate(); err != nil {
		return err
	}
	return nil
}

type metricWire struct {
	Namespace  string       `json:"namespace,omitzero"`
	Name       MetricName   `json:"name"`
	Unit       string       `json:"unit,omitzero"`
	Direction  Direction    `json:"direction,omitzero"`
	Parameters metadata.Map `json:"parameters,omitzero"`
}

func (m *Metric) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := m.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, &metricWire{
		Namespace: m.namespace, Name: m.name, Unit: m.unit,
		Direction: m.direction, Parameters: m.parameters,
	})
}

func (m *Metric) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var wire metricWire
	if err := jsoncodec.Admit(decoder, &wire, ErrInvalidMetric, "metric", nil); err != nil {
		return err
	}
	value, err := NewMetric(MetricConfig(wire))
	if err != nil {
		return err
	}
	*m = value
	return nil
}

const identitySeparator = "/"

func qualifiedName(namespace, name string) string {
	if namespace == "" {
		return name
	}
	return namespace + identitySeparator + name
}

func validateMetricPart(label, value string, optional bool) error {
	if !utf8.ValidString(value) {
		return fmt.Errorf("%w: %s must be valid UTF-8", ErrInvalidMetric, label)
	}
	if value == "" && optional {
		return nil
	}
	if value == "" || value != strings.TrimSpace(value) || strings.Contains(value, identitySeparator) {
		return fmt.Errorf("%w: %s must be non-empty without surrounding whitespace or slashes", ErrInvalidMetric, label)
	}
	return nil
}
