package builder

import (
	"context"
	"errors"
	"fmt"
	"reflect"

	"ofam.dev/o-sqlite/subsystems/values"
)

// ValueSampler returns distinct text values for a column and literal prefix.
type ValueSampler interface {
	DistinctValues(ctx context.Context, table, column, prefix string, limit int) ([]string, error)
}

func availableSampler(sampler ValueSampler) ValueSampler {
	switch value := reflect.ValueOf(sampler); value.Kind() {
	case reflect.Chan, reflect.Func, reflect.Interface, reflect.Map, reflect.Pointer, reflect.Slice:
		if value.IsNil() {
			return nil
		}
	}
	return sampler
}

func (s *Session) sampleValues(ctx context.Context, columns []values.ColumnRef, filter string) ([]choice, error) {
	const sampleLimit = 50
	var options []choice
	var sampleErr error
	seen := make(map[string]bool)
	for _, column := range columns {
		samples, err := s.sampler.DistinctValues(ctx, column.Table, column.Column, filter, sampleLimit)
		if err != nil {
			sampleErr = errors.Join(sampleErr, fmt.Errorf("sample %s: %w", column, err))
		}
		for _, sample := range samples {
			if !seen[sample] {
				label := sample
				if sample == "" {
					label = `""`
				}
				options = append(options, choice{OptionItem: values.OptionItem{ID: sample, Label: label}})
				seen[sample] = true
			}
		}
	}
	return options, sampleErr
}
