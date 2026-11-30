// Copyright (c) Roman Atachiants and contributors. All rights reserved.
// Licensed under the MIT license. See LICENSE file in the project root for details.

package lua

import (
	"reflect"

	lua "github.com/yuin/gopher-lua"
)

type scalar[T any] interface {
	check(*lua.LState, int) T
	lvalue(*lua.LState) lua.LValue
}

func (Number) check(l *lua.LState, index int) Number { return Number(l.CheckNumber(index)) }
func (String) check(l *lua.LState, index int) String { return String(l.CheckString(index)) }
func (Bool) check(l *lua.LState, index int) Bool     { return Bool(l.CheckBool(index)) }

var builtin = make(map[reflect.Type]func(any) lua.LGFunction, 15)

func init() {
	registerScalar[Number]()
	registerScalar[String]()
	registerScalar[Bool]()
}

func registerScalar[T scalar[T]]() {
	builtin[reflect.TypeFor[func(T) error]()] = func(callback any) lua.LGFunction {
		call := callback.(func(T) error)
		return func(l *lua.LState) int {
			var value T
			if err := call(value.check(l, 1)); err != nil {
				l.RaiseError("%s", err.Error())
			}
			return 0
		}
	}
	builtin[reflect.TypeFor[func() (T, error)]()] = func(callback any) lua.LGFunction {
		call := callback.(func() (T, error))
		return func(l *lua.LState) int {
			value, err := call()
			if err != nil {
				l.RaiseError("%s", err.Error())
				return 0
			}
			l.Push(value.lvalue(l))
			return 1
		}
	}
	registerTransform[T, Number]()
	registerTransform[T, String]()
	registerTransform[T, Bool]()
}

func registerTransform[In scalar[In], Out scalar[Out]]() {
	builtin[reflect.TypeFor[func(In) (Out, error)]()] = func(callback any) lua.LGFunction {
		call := callback.(func(In) (Out, error))
		return func(l *lua.LState) int {
			var input In
			value, err := call(input.check(l, 1))
			if err != nil {
				l.RaiseError("%s", err.Error())
				return 0
			}
			l.Push(value.lvalue(l))
			return 1
		}
	}
}
