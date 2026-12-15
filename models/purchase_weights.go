package models

import (
	"bytes"
	"encoding/json"
	"errors"
)

// PurchaseWeights rejects duplicate measurements rather than silently taking the last one.
type PurchaseWeights map[string]string

func (p *PurchaseWeights) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	start, err := dec.Token()
	if err != nil {
		return err
	}
	if start == nil {
		*p = nil
		return nil
	}
	if start != json.Delim('{') {
		return errors.New("expected purchase weights by ingredient")
	}
	weights := PurchaseWeights{}
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return err
		}
		id, ok := key.(string)
		if !ok {
			return errors.New("expected an ingredient ID")
		}
		if _, duplicate := weights[id]; duplicate {
			return errors.New("duplicate ingredient purchase")
		}
		var grams string
		if err = dec.Decode(&grams); err != nil {
			return err
		}
		weights[id] = grams
	}
	if _, err = dec.Token(); err != nil {
		return err
	}
	*p = weights
	return nil
}
