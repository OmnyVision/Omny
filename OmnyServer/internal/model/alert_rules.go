package model

import (
	"errors"
	"fmt"
	"math"
)

var ErrInvalidRule = errors.New("invalid alert rule")

func (s EventSuppression) Validate() error {
	if s.ActiveUntil < 0 {
		return fmt.Errorf("%w: active_until must be non-negative", ErrInvalidRule)
	}
	for key, value := range s.Conditions {
		switch key {
		case "severity_min":
			var n float64
			switch v := value.(type) {
			case int:
				n = float64(v)
			case float64:
				n = v
			default:
				return fmt.Errorf("%w: severity_min must be a number", ErrInvalidRule)
			}
			if n < 0 || n > 5 || math.Trunc(n) != n {
				return fmt.Errorf("%w: severity_min must be an integer from 0 to 5", ErrInvalidRule)
			}
		case "name_contains", "host_contains":
			if _, ok := value.(string); !ok {
				return fmt.Errorf("%w: %s must be a string", ErrInvalidRule, key)
			}
		default:
			return fmt.Errorf("%w: unsupported suppression condition", ErrInvalidRule)
		}
	}
	return nil
}

func (c *EventCorrelation) SetDefaults() {
	if c.GroupBy == "" {
		c.GroupBy = "tag"
	}
	if c.Action == "" {
		c.Action = "link"
	}
}

func (c EventCorrelation) Validate() error {
	switch c.GroupBy {
	case "tag", "host", "trigger":
	default:
		return fmt.Errorf("%w: group_by must be tag, host or trigger", ErrInvalidRule)
	}
	if c.Action != "link" && c.Action != "suppress" {
		return fmt.Errorf("%w: action must be link or suppress", ErrInvalidRule)
	}
	return nil
}
