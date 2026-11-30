// Copyright (c) Roman Atachiants and contributors. All rights reserved.
// Licensed under the MIT license. See LICENSE file in the project root for details.

package lua

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"runtime"
	"sync"

	"github.com/kelindar/lua/json"
	lua "github.com/yuin/gopher-lua"
	"github.com/yuin/gopher-lua/parse"
)

var (
	errInvalidScript = errors.New("lua: script is not in a valid state")
)

// Script represents a LUA script
type Script struct {
	lock sync.RWMutex
	name string             // The name of the script
	conc int                // The concurrency setting for the VM pool
	pool pool               // The pool of runtimes for concurrent use
	mods []Module           // The injected modules
	libs libraryList        // A non-nil list enables restricted library loading
	code *lua.FunctionProto // The precompiled code
}

// New creates a script from an io.Reader. By default it opens all built-in
// libraries and preloads JSON. Use Standard to select a subset.
func New(name string, source io.Reader, concurrency int, modules ...Module) (*Script, error) {
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}

	script := &Script{
		name: name,
		conc: concurrency,
	}
	for _, module := range modules {
		selection, ok := module.(libraryList)
		if !ok {
			script.mods = append(script.mods, module)
			continue
		}
		for _, name := range selection {
			if _, ok := restrictedLibraries[name]; !ok {
				return nil, fmt.Errorf("lua: unsupported library %q", name)
			}
		}
		if script.libs == nil {
			script.libs = libraryList{}
		}
		script.libs = append(script.libs, selection...)
	}
	return script, script.Update(source)
}

// Standard selects which built-in libraries a script can use. The available
// names are channel, coroutine, json, math, string, and table. Standard() opens
// none of them. Multiple selections are combined.
// Basic Lua functions remain available. The script can only require libraries
// and modules registered in memory. Pass each custom module explicitly,
// including dependencies of Lua modules.
func Standard(names ...string) Module {
	return append(libraryList{}, names...)
}

type libraryList []string

// FromReader reads a script fron an io.Reader
func FromReader(name string, r io.Reader, modules ...Module) (*Script, error) {
	return New(name, r, 0, modules...)
}

// FromString reads a script fron a string
func FromString(name, code string, modules ...Module) (*Script, error) {
	return New(name, bytes.NewBufferString(code), 0, modules...)
}

// Name returns the name of the script
func (s *Script) Name() string {
	return s.name
}

// Concurrency returns the concurrency setting of the script
func (s *Script) Concurrency() int {
	return s.conc
}

// Run runs the main function of the script with arguments.
func (s *Script) Run(ctx context.Context, args ...any) (Value, error) {

	// Protect swapping of the pools when the script is updated.
	s.lock.RLock()
	defer s.lock.RUnlock()

	// Acquire and release the pool of VMs, given our read lock we can still
	// enter here concurrently so the pool must also be thread-safe.
	if s.pool == nil {
		return nil, errInvalidScript
	}
	vm := s.pool.Acquire()
	defer s.pool.Release(vm)

	// Run the script
	return vm.Run(ctx, args)
}

// Update updates the content of the script.
func (s *Script) Update(r io.Reader) error {
	code, err := s.compile(r)
	if err != nil {
		return err
	}

	// Protect from now on, as we need to update the script while loading
	s.lock.Lock()
	defer s.lock.Unlock()

	pool, err := newPool(s, code)
	if err != nil {
		return err
	}
	s.code = code
	s.pool = pool
	return nil
}

// Compile compiles a script into a function that can be shared.
func (s *Script) compile(r io.Reader) (*lua.FunctionProto, error) {
	reader := bufio.NewReader(r)
	chunk, err := parse.Parse(reader, s.name)
	if err != nil {
		return nil, err
	}

	// Compile into a function
	return lua.Compile(chunk, s.name)
}

// LoadModules loads in the prerequisite modules
func (s *Script) loadModules(runtime *lua.LState, restricted bool) error {
	if restricted {
		if err := s.libs.inject(runtime, true); err != nil {
			return err
		}
	} else {
		runtime.PreloadModule("json", json.Loader)
	}
	for _, m := range s.mods {
		if err := m.inject(runtime, restricted); err != nil {
			return err
		}
	}

	return nil
}

// Close closes the script and cleanly disposes of its resources.
func (s *Script) Close() error {
	return nil
}

// findFunction extracts a global function
func findFunction(runtime *lua.LState, name string) (*lua.LFunction, error) {
	fn := runtime.GetGlobal(name)
	if fn == nil || fn.Type() != lua.LTFunction {
		return nil, fmt.Errorf("lua: %s() function not found", name)
	}

	return fn.(*lua.LFunction), nil
}

// --------------------------------------------------------------------

// VM represents a single VM which can only be ran serially.
type vm struct {
	exec *lua.LState
	main *lua.LFunction
}

// newVM creates a new VM for a script
func newVM(s *Script, code *lua.FunctionProto) (*vm, error) {
	restricted := s.libs != nil
	l := newState(restricted)
	if restricted {
		openRestricted(l)
	}

	if err := s.loadModules(l, restricted); err != nil {
		l.Close()
		return nil, err
	}
	if restricted {
		preloadOnly(l)
	}

	l.Push(l.NewFunctionFromProto(code))
	if err := l.PCall(0, 0, nil); err != nil {
		l.Close()
		return nil, err
	}

	main, _ := findFunction(l, "main")
	return &vm{exec: l, main: main}, nil
}

// Run runs the main function of the script with arguments.
func (v *vm) Run(ctx context.Context, args []any) (Value, error) {
	if v.main == nil {
		return nil, errInvalidScript
	}

	// Push the arguments into the state
	exec := v.exec
	exec.SetContext(ctx)
	defer exec.RemoveContext()
	exec.Push(v.main)
	for _, arg := range args {
		exec.Push(lvalueOf(exec, arg))
	}

	// Call the main function
	if err := exec.PCall(len(args), 1, nil); err != nil {
		return nil, err
	}

	// Pop the returned value
	result := exec.Get(-1)
	exec.Pop(1)
	return resultOf(result), nil
}

// newState creates a new LUA state
func newState(restricted bool) *lua.LState {
	return lua.NewState(lua.Options{
		SkipOpenLibs:        restricted,
		RegistrySize:        1024 * 4,   // this is the initial size of the registry
		RegistryMaxSize:     1024 * 128, // this is the maximum size that the registry can grow to. If set to `0` (the default) then the registry will not auto grow
		RegistryGrowStep:    32,         // this is how much to step up the registry by each time it runs out of space. The default is `32`.
		CallStackSize:       64,         // this is the maximum callstack size of this LState
		MinimizeStackMemory: true,       // Defaults to `false` if not specified. If set, the callstack will auto grow and shrink as needed up to a max of `CallStackSize`. If not set, the callstack will be fixed at `CallStackSize`.
	})
}

var restrictedLibraries = map[string]lua.LGFunction{
	"channel":   lua.OpenChannel,
	"coroutine": lua.OpenCoroutine,
	"json":      json.Loader,
	"math":      lua.OpenMath,
	"string":    lua.OpenString,
	"table":     lua.OpenTable,
}

func openRestricted(l *lua.LState) {
	for _, open := range []lua.LGFunction{lua.OpenPackage, lua.OpenBase} {
		l.CallByParam(lua.P{Fn: l.NewFunction(open)}, lua.LString(""))
	}
	for _, name := range []string{"dofile", "loadfile", "module", "print", "_printregs", "collectgarbage"} {
		l.SetGlobal(name, lua.LNil)
	}
}

func (libraries libraryList) inject(l *lua.LState, _ bool) error {
	for _, name := range libraries {
		if name == "json" {
			l.PreloadModule(name, json.Loader)
			continue
		}
		l.CallByParam(lua.P{Fn: l.NewFunction(restrictedLibraries[name])}, lua.LString(name))
	}
	return nil
}

func preloadOnly(l *lua.LState) {
	// The default preload searcher reads the global package table. Capture the
	// table of registered loaders so require can work without exposing package.
	preload := l.GetField(l.GetGlobal("package"), "preload").(*lua.LTable)
	loaders := l.NewTable()
	loaders.RawSetInt(1, l.NewFunction(func(l *lua.LState) int {
		l.Push(preload.RawGetString(l.CheckString(1)))
		return 1
	}))
	registry := l.Get(lua.RegistryIndex)
	l.SetField(registry, "_LOADERS", loaders)
	l.SetField(l.GetField(registry, "_LOADED"), "package", lua.LNil)
	l.SetGlobal("package", lua.LNil)
}

// --------------------------------------------------------------------

// defaultConcurrency sets the default concurrency for the VM pool
var defaultConcurrency = int(math.Min(
	float64(runtime.GOMAXPROCS(-1)), float64(runtime.NumCPU()),
))

// Pool holds a pool of runtimes.
type pool chan *vm

// newPool creates a new pool of runtimes.
func newPool(s *Script, code *lua.FunctionProto) (pool, error) {
	pool := make(pool, s.conc)
	for i := 0; i < s.conc; i++ {
		vm, err := newVM(s, code)
		if err != nil {
			for len(pool) > 0 {
				(<-pool).exec.Close()
			}
			return nil, err
		}

		pool <- vm
	}

	return pool, nil
}

// Acquire gets a state from the pool.
func (p pool) Acquire() (vm *vm) {
	return <-p // Wait until we have a VM
}

// Release returns a state to the pool.
func (p pool) Release(vm *vm) {
	select {
	case p <- vm:
	default: // Discard
	}
}
