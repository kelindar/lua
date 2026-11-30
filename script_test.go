// Copyright (c) Roman Atachiants and contributors. All rights reserved.
// Licensed under the MIT license. See LICENSE file in the project root for details.

package lua

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRestrictedLibraries(t *testing.T) {
	t.Run("allowlist survives reload", func(t *testing.T) {
		module := &NativeModule{Name: "host"}
		require.NoError(t, module.Register("value", func() (Number, error) { return 7, nil }))
		libraries := []string{"math"}
		const source = `
			assert(os == nil and io == nil and debug == nil and package == nil)
			assert(dofile == nil and loadfile == nil and string == nil)
			assert(not pcall(require, "string"))
			assert(not pcall(require, "package"))
			assert(not pcall(require, "fixtures.module"))
			local host = require("host")
			local json = require("json")
			function main() return math.abs(-host.value()) + json.decode("2") end
		`
		selection := Standard(libraries...)
		libraries[0] = "string"
		s, err := New("restricted.lua", strings.NewReader(source), 2, selection, module, Standard("json"))
		require.NoError(t, err)
		require.NoError(t, s.Update(strings.NewReader(source)))
		require.Error(t, s.Update(strings.NewReader(`require("io")`)))
		for i := 0; i < 2; i++ {
			out, err := s.Run(context.Background())
			require.NoError(t, err)
			assert.Equal(t, Number(9), out)
		}
	})

	t.Run("empty allowlist", func(t *testing.T) {
		_, err := FromString("restricted.lua", `
			assert(math == nil and table == nil and coroutine == nil and channel == nil)
			assert(not pcall(require, "json"))
		`, Standard())
		assert.NoError(t, err)
	})

	t.Run("default libraries", func(t *testing.T) {
		_, err := New("default.lua", strings.NewReader(`
			assert(math and string and table and coroutine and channel)
			assert(os and io and debug and package)
			assert(require("json"))
		`), 1)
		assert.NoError(t, err)
	})

	t.Run("explicit script dependencies", func(t *testing.T) {
		dep := &NativeModule{Name: "dep"}
		script, err := New("wrapper.lua", strings.NewReader(`return require("dep")`), 1, dep)
		require.NoError(t, err)
		wrapper := &ScriptModule{Name: "wrapper", Script: script}
		const source = `local wrapper = require("wrapper")`
		_, err = New("restricted.lua", strings.NewReader(source), 1, Standard(), wrapper)
		require.ErrorContains(t, err, "module dep not found")
		_, err = New("restricted.lua", strings.NewReader(source), 1, Standard(), wrapper, dep)
		assert.NoError(t, err)
	})

	t.Run("unsupported library", func(t *testing.T) {
		_, err := New("restricted.lua", strings.NewReader(""), 1, Standard("io"))
		assert.ErrorContains(t, err, `unsupported library "io"`)
	})
}

func newScript(file string, mods ...Module) (*Script, error) {
	f, _ := os.Open(file)
	mods = append(mods, testModule())
	return FromReader("test.lua", f, mods...)
}

type Person struct {
	Name string
}

/*
Benchmark_Serial/fib-10         	 7079620	       169.1 ns/op	      16 B/op	       2 allocs/op
Benchmark_Serial/empty-10       	 9799070	       122.8 ns/op	       0 B/op	       0 allocs/op
Benchmark_Serial/update-10      	 1353627	       880.6 ns/op	     224 B/op	      14 allocs/op
Benchmark_Serial/table-10       	 3123861	       386.4 ns/op	      57 B/op	       3 allocs/op
Benchmark_Serial/sleep-sigle-10 	     100	  11010793 ns/op	       0 B/op	       0 allocs/op
Benchmark_Serial/sleep-multi-10 	    1093	   1108391 ns/op	       0 B/op	       0 allocs/op
*/
func Benchmark_Serial(b *testing.B) {
	b.Run("fib", func(b *testing.B) {
		s, _ := newScript("fixtures/fib.lua")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.Run(context.Background(), 1)
		}
	})

	b.Run("empty", func(b *testing.B) {
		s, _ := newScript("fixtures/empty.lua")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.Run(context.Background())
		}
	})

	b.Run("update", func(b *testing.B) {
		s, _ := newScript("fixtures/update.lua")
		input := &Person{Name: "Roman"}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.Run(context.Background(), input)
		}
	})

	b.Run("table", func(b *testing.B) {
		s, _ := newScript("fixtures/empty.lua")
		input := Table{
			"hello": String("world"),
			"next":  Bool(true),
			"age":   Number(10),
		}

		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.Run(context.Background(), input)
		}
	})

	b.Run("sleep-sigle", func(b *testing.B) {
		s, _ := newScript("fixtures/sleep.lua")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.Run(context.Background())
		}
	})

	b.Run("sleep-multi", func(b *testing.B) {
		s, _ := newScript("fixtures/sleep.lua")
		b.RunParallel(func(pb *testing.PB) {
			b.ReportAllocs()
			b.ResetTimer()
			for pb.Next() {
				s.Run(context.Background())
			}
		})
	})

}

/*
cpu: Intel(R) Core(TM) i7-9750H CPU @ 2.60GHz
Benchmark_Module/echo-12         	 2925387	       405.3 ns/op	      48 B/op	       3 allocs/op
Benchmark_Module/hash-12         	 3037982	       388.2 ns/op	      32 B/op	       3 allocs/op
*/
func Benchmark_Module(b *testing.B) {
	b.Run("echo", func(b *testing.B) {
		s, _ := newScript("fixtures/echo.lua")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.Run(context.Background(), "abc")
		}
	})

	b.Run("hash", func(b *testing.B) {
		s, _ := newScript("fixtures/hash.lua")
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			s.Run(context.Background(), "abc")
		}
	})
}

// Benchmark_Fib_Parallel-8   	 3893732	       268 ns/op	      16 B/op	       2 allocs/op
func Benchmark_Fib_Parallel(b *testing.B) {
	s, _ := newScript("fixtures/fib.lua")
	b.ReportAllocs()
	b.ResetTimer()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			s.Run(context.Background(), 1)
		}
	})
}

func Test_Update(t *testing.T) {
	s, err := newScript("fixtures/update.lua")
	assert.NoError(t, err)
	assert.Equal(t, "test.lua", s.Name())

	input := &Person{
		Name: "Roman",
	}
	out, err := s.Run(context.Background(), input)
	assert.NoError(t, err)
	assert.Equal(t, TypeString, out.Type())
	assert.Equal(t, "Updated", input.Name)
	assert.Equal(t, "Updated", out.String())
}

func Test_Fib(t *testing.T) {

	s, err := newScript("fixtures/fib.lua")
	assert.NoError(t, err)

	out, err := s.Run(context.Background(), 10)
	assert.NoError(t, err)
	assert.Equal(t, TypeNumber, out.Type())
	assert.Equal(t, Number(89), out.(Number))
	assert.Equal(t, "89", out.String())

	err = s.Close()
	assert.NoError(t, err)
}

func Test_Empty(t *testing.T) {
	s, err := newScript("fixtures/empty.lua")
	assert.NoError(t, err)

	out, err := s.Run(context.Background())
	assert.NoError(t, err)
	assert.Equal(t, TypeNil, out.Type())
}

func Test_Print(t *testing.T) {
	s, err := newScript("fixtures/print.lua")
	assert.NoError(t, err)

	out, err := s.Run(context.Background(), &Person{
		Name: "Roman",
	})
	assert.NoError(t, err)
	assert.Equal(t, TypeString, out.Type())
	assert.Equal(t, "Hello, Roman!", out.String())
}

func Test_InvalidScript(t *testing.T) {
	_, err := FromString("", `
	xxx main()
		local x = 1
	end`)
	assert.Error(t, err)
}

func Test_NoMain(t *testing.T) {

	{
		s, err := FromString("", `main = 1`)
		assert.NoError(t, err)

		_, err = s.Run(context.Background())
		assert.Error(t, err)
	}

	{
		s, err := FromString("", `
		function notmain()
			local x = 1
		end`)
		assert.NoError(t, err)

		_, err = s.Run(context.Background())
		assert.Error(t, err)
	}

	{
		s, err := FromString("", `
		function xxx()
			local x = 1
		end`)
		assert.NoError(t, err)

		_, err = s.Run(context.Background())
		assert.Error(t, err)
	}
}

func Test_Error(t *testing.T) {
	{
		_, err := FromString("", `
		error() 
		function main()
			local x = 1
		end`)
		assert.Error(t, err)
	}

	{
		s, err := FromString("", `
		function main()
			error() 
		end`)
		assert.NoError(t, err)
		_, err = s.Run(context.Background())
		assert.Error(t, err)
	}
}

func Test_JSON(t *testing.T) {
	input := map[string]any{
		"a": 123,
		"b": "hello",
		"c": 10.15,
		"d": true,
		"e": &Person{Name: "Roman"},
	}

	s, err := newScript("fixtures/json.lua")
	assert.NoError(t, err)

	out, err := s.Run(context.Background(), input)
	assert.NoError(t, err)
	assert.Equal(t, TypeString, out.Type())
	assert.Equal(t, `{"a":123,"b":"hello","c":10.15,"d":true,"e":{"Name":"Roman"}}`,
		out.String())
}

func TestPooledTables(t *testing.T) {
	input := []any{
		Table{"hello": String("world")},
		Array{String("hello"), String("world")},
		Strings{"hello", "world"},
		Bools{true, false},
		Numbers{1, 2, 3},
	}

	s, err := newScript("fixtures/json.lua")
	assert.NoError(t, err)

	out, err := s.Run(context.Background(), input...)
	assert.NoError(t, err)
	assert.Equal(t, TypeString, out.Type())
	assert.Equal(t, `{"hello":"world"}`,
		out.String())
}

func TestNewScript(t *testing.T) {
	f, _ := os.Open("fixtures/json.lua")
	s, err := New("test.lua", f, 10)
	assert.NoError(t, err)
	assert.Equal(t, 10, s.Concurrency())
}

func TestEmptyArray(t *testing.T) {
	s, err := newScript("fixtures/array.lua")
	assert.NoError(t, err)

	out, err := s.Run(context.Background())
	b, err := json.Marshal(out)
	assert.NoError(t, err)

	assert.JSONEq(t, `{
		"empty": [],
		"empty_map": [],
		"array": [1, 2, 3],
		"table": [{"apple": 5}],
		"str": ["hello"],
		"int": [12],
		"bool": [true],
		"float": [12.34],
		"empties": [[]]
	}`, string(b))
}
