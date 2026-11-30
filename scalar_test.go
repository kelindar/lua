// Copyright (c) Roman Atachiants and contributors. All rights reserved.
// Licensed under the MIT license. See LICENSE file in the project root for details.

package lua

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type scalarValue[T any] interface {
	scalar[T]
	Value
}

func TestScalarCallbacks(t *testing.T) {
	t.Run("number", func(t *testing.T) { testScalarCallbacks(t, Number(42)) })
	t.Run("string", func(t *testing.T) { testScalarCallbacks(t, String("hello")) })
	t.Run("bool", func(t *testing.T) { testScalarCallbacks(t, Bool(true)) })
}

func testScalarCallbacks[T scalarValue[T]](t *testing.T, value T) {
	t.Run("argument", func(t *testing.T) {
		var failure error
		callback := func(input T) error {
			assert.Equal(t, value, input)
			return failure
		}
		checkScalarCallback(t, callback, &failure, Nil{}, value)
	})
	t.Run("result", func(t *testing.T) {
		var failure error
		callback := func() (T, error) { return value, failure }
		checkScalarCallback(t, callback, &failure, value)
	})
	t.Run("returns number", func(t *testing.T) { testScalarTransform(t, value, Number(7)) })
	t.Run("returns string", func(t *testing.T) { testScalarTransform(t, value, String("world")) })
	t.Run("returns bool", func(t *testing.T) { testScalarTransform(t, value, Bool(false)) })
}

func testScalarTransform[In scalarValue[In], Out scalarValue[Out]](t *testing.T, argument In, result Out) {
	var failure error
	callback := func(input In) (Out, error) {
		assert.Equal(t, argument, input)
		return result, failure
	}
	checkScalarCallback(t, callback, &failure, result, argument)
}

func checkScalarCallback(t *testing.T, callback any, failure *error, want Value, args ...any) {
	t.Helper()
	require.Contains(t, builtin, reflect.TypeOf(callback))
	s := scalarScript(t, callback)
	got, err := s.Run(context.Background(), args...)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	*failure = errors.New("callback failed (50%)")
	_, err = s.Run(context.Background(), args...)
	assert.ErrorContains(t, err, (*failure).Error())
}

func TestScalarArguments(t *testing.T) {
	t.Run("coerce numeric string and ignore extra arguments", func(t *testing.T) {
		s := scalarScript(t, func(n Number) (Number, error) { return n + 1, nil })
		got, err := s.Run(context.Background(), String("41"), Bool(true))
		require.NoError(t, err)
		assert.Equal(t, Number(42), got)
	})
	t.Run("coerce number to string", func(t *testing.T) {
		s := scalarScript(t, func(value String) (String, error) { return value, nil })
		got, err := s.Run(context.Background(), Number(42))
		require.NoError(t, err)
		assert.Equal(t, String("42"), got)
	})
	t.Run("reject non-boolean", func(t *testing.T) {
		s := scalarScript(t, func(b Bool) (Bool, error) { return b, nil })
		_, err := s.Run(context.Background(), Number(1))
		assert.ErrorContains(t, err, "boolean expected")
	})
}

func scalarScript(t *testing.T, callback any) *Script {
	t.Helper()
	module := &NativeModule{Name: "test"}
	require.NoError(t, module.Register("call", callback))
	s, err := New("scalar.lua", strings.NewReader(`
		local call = require("test").call
		function main(...) return call(...) end
	`), 1, module)
	require.NoError(t, err)
	return s
}
