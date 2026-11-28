package history

import (
	"bytes"
	"encoding/json"
	"errors"
)

// Ограниченный массив записей входного JSON-запроса.
type Records[T any] []T

func (r *Records[T]) UnmarshalJSON(b []byte) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	start, err := dec.Token()
	if err != nil || start != json.Delim('[') {
		return errors.New("expected data array")
	}
	values := make([]T, 0)
	for dec.More() {
		if len(values) == MaxSamples {
			return errors.New("too many records")
		}
		var v T
		if err := dec.Decode(&v); err != nil {
			return err
		}
		values = append(values, v)
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	*r = values
	return nil
}
