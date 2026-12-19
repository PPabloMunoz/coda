package tags

// Pooled Wazero plumbing for the TagLib WASM module.
//
// go.senan.xyz/taglib compiles its WASM blob once but instantiates a fresh
// module instance for every ReadTags/WriteTags/WriteImage call (~200µs and
// ~240KB of allocations per call, almost all instance setup). Tag reads run
// per scanned file and writes per linked file, so this layer reimplements
// the fork's runtime/call plumbing (adapted from go.senan.xyz/taglib under
// its LGPL-2.1 license; the Go plumbing originates from the tetratelabs
// wazero examples, Apache-2.0) with a small pool of reusable instances.
//
// The WASM blob itself is not copied: it is linked from the exact pinned
// go.senan.xyz/taglib version's embedded binary, so dependency bumps keep
// tracking upstream. Instances are keyed by the file's directory and
// read-only/read-write mount, are retired after a bounded number of uses
// (host-side argument buffers are malloc'd in the guest and never freed, so
// unbounded reuse would grow guest memory), and are discarded after errors,
// panics, and whole-image writes (which malloc the full image guest-side).

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	_ "unsafe"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/imports/wasi_snapshot_preview1"

	"go.senan.xyz/taglib"
)

// taglibBinary is the WASM blob embedded by go.senan.xyz/taglib, linked
// directly so pooled instances run the identical pinned build the fork's
// own calls use. Fragile by design: if the fork renames its binary variable
// the link fails loudly at build time instead of silently diverging.

//go:linkname taglibBinary go.senan.xyz/taglib.binary
var taglibBinary []byte

const (
	// maxIdleModules bounds pooled idle instances across all dirs/modes.
	maxIdleModules = 8
	// maxModuleUses retires an instance after this many calls, bounding
	// guest-memory growth from never-freed host argument buffers and any
	// per-call state the C++ side retains.
	maxModuleUses = 128
)

type pooledRuntime struct {
	wazero.Runtime
	wazero.CompiledModule
}

var getPooledRuntime = sync.OnceValues(func() (pooledRuntime, error) {
	return newPooledRuntime()
})

func newPooledRuntime() (pooledRuntime, error) {
	if len(taglibBinary) == 0 {
		return pooledRuntime{}, fmt.Errorf("tags: embedded taglib WASM binary unavailable")
	}
	ctx := context.Background()

	compilationCache, err := wazero.NewCompilationCacheWithDir(
		filepath.Join(os.TempDir(), fmt.Sprintf("go-taglib-wasm-%d", os.Getuid())))
	if err != nil {
		// Fall back to an in-memory compilation cache.
		compilationCache = wazero.NewCompilationCache()
	}

	runtime := wazero.NewRuntimeWithConfig(ctx,
		wazero.NewRuntimeConfig().WithCompilationCache(compilationCache))
	wasi_snapshot_preview1.MustInstantiate(ctx, runtime)

	_, err = runtime.
		NewHostModuleBuilder("env").
		NewFunctionBuilder().WithFunc(func(int32) int32 { panic("__cxa_allocate_exception") }).Export("__cxa_allocate_exception").
		NewFunctionBuilder().WithFunc(func(int32, int32, int32) { panic("__cxa_throw") }).Export("__cxa_throw").
		Instantiate(ctx)
	if err != nil {
		return pooledRuntime{}, err
	}

	compiled, err := runtime.CompileModule(ctx, taglibBinary)
	if err != nil {
		return pooledRuntime{}, err
	}
	return pooledRuntime{Runtime: runtime, CompiledModule: compiled}, nil
}

// pooledModule is one instantiated WASM module plus its pool bookkeeping.
type pooledModule struct {
	mod  api.Module
	key  string
	uses atomic.Int64
}

var modulePool = struct {
	sync.Mutex
	idle      map[string][]*pooledModule
	idleTotal int
}{idle: make(map[string][]*pooledModule)}

func poolKey(dir string, readOnly bool) string {
	if readOnly {
		return dir + "\x00ro"
	}
	return dir + "\x00rw"
}

func acquireModule(dir string, readOnly bool) (*pooledModule, error) {
	key := poolKey(dir, readOnly)
	modulePool.Lock()
	if stack := modulePool.idle[key]; len(stack) > 0 {
		m := stack[len(stack)-1]
		modulePool.idle[key] = stack[:len(stack)-1]
		modulePool.idleTotal--
		modulePool.Unlock()
		m.uses.Add(1)
		return m, nil
	}
	modulePool.Unlock()

	rt, err := getPooledRuntime()
	if err != nil {
		return nil, fmt.Errorf("init module: %w", err)
	}
	fsConfig := wazero.NewFSConfig()
	if readOnly {
		fsConfig = fsConfig.WithReadOnlyDirMount(dir, wasmPath(dir))
	} else {
		fsConfig = fsConfig.WithDirMount(dir, wasmPath(dir))
	}
	cfg := wazero.NewModuleConfig().
		WithName("").
		WithStartFunctions("_initialize").
		WithFSConfig(fsConfig)
	mod, err := rt.InstantiateModule(context.Background(), rt.CompiledModule, cfg)
	if err != nil {
		return nil, fmt.Errorf("init module: %w", err)
	}
	m := &pooledModule{mod: mod, key: key}
	m.uses.Store(1)
	return m, nil
}

// releaseModule returns m to the pool unless discard is set or the
// instance is worn out or the idle pool is full, in which case it is
// closed. The caller must no longer use m after release.
func releaseModule(m *pooledModule, discard bool) {
	if discard || m.uses.Load() >= maxModuleUses {
		_ = m.mod.Close(context.Background())
		return
	}
	modulePool.Lock()
	if modulePool.idleTotal >= maxIdleModules {
		modulePool.Unlock()
		_ = m.mod.Close(context.Background())
		return
	}
	modulePool.idle[m.key] = append(modulePool.idle[m.key], m)
	modulePool.idleTotal++
	modulePool.Unlock()
}

// withPooledModule borrows an instance for dir, runs fn, and releases it.
// Any error or panic during fn discards the instance (state is unknown);
// panics are re-raised after discarding, preserving the fork's behavior.
// discardAfter forces retirement even on success (whole-image writes).
func withPooledModule(ctx context.Context, dir string, readOnly, discardAfter bool, fn func(*pooledModule) error) (err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	pm, err := acquireModule(dir, readOnly)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		releaseModule(pm, true)
		return err
	}
	discard := discardAfter
	defer func() {
		if p := recover(); p != nil {
			releaseModule(pm, true)
			panic(p)
		}
	}()
	err = fn(pm)
	if err != nil {
		discard = true
	}
	releaseModule(pm, discard)
	return err
}

// guestSize converts a host length to the guest's 32-bit size type,
// panicking on values that cannot occur for tag strings/images here but
// would truncate silently if they ever did.
func guestSize(n int) uint32 {
	if n < 0 || int64(n) > math.MaxUint32 {
		panic("tags: guest size out of 32-bit range")
	}
	return uint32(n)
}

// guestUint32 converts a WASM result word to a guest pointer/size,
// panicking if the guest returned a value wider than its 32-bit types.
func guestUint32(val uint64) uint32 {
	if val > math.MaxUint32 {
		panic("tags: guest value out of 32-bit range")
	}
	return uint32(val)
}

func (m *pooledModule) malloc(ctx context.Context, size uint32) uint32 {
	var ptr wasmUint32
	if err := m.call(ctx, "malloc", &ptr, wasmUint32(size)); err != nil {
		panic(err)
	}
	if ptr == 0 {
		panic("no ptr")
	}
	return uint32(ptr)
}

func (m *pooledModule) call(ctx context.Context, name string, dest wasmResult, args ...wasmArg) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	params := make([]uint64, 0, len(args))
	for _, a := range args {
		params = append(params, a.encode(ctx, m))
	}
	results, err := m.mod.ExportedFunction(name).Call(ctx, params...)
	if err != nil {
		return fmt.Errorf("call %q: %w", name, err)
	}
	if len(results) == 0 {
		return nil
	}
	dest.decode(m, results[0])
	return nil
}

type wasmArg interface {
	encode(context.Context, *pooledModule) uint64
}

type wasmResult interface {
	decode(*pooledModule, uint64)
}

type wasmBool bool

func (b *wasmBool) decode(_ *pooledModule, val uint64) { *b = val == 1 }

type wasmInt int

func (i wasmInt) encode(context.Context, *pooledModule) uint64 {
	return uint64(guestSize(int(i)))
}

type wasmUint8 uint8

func (u wasmUint8) encode(context.Context, *pooledModule) uint64 { return uint64(u) }

type wasmUint32 uint32

func (u wasmUint32) encode(context.Context, *pooledModule) uint64 { return uint64(u) }
func (u *wasmUint32) decode(_ *pooledModule, val uint64) {
	*u = wasmUint32(guestUint32(val))
}

type wasmString string

func (s wasmString) encode(ctx context.Context, m *pooledModule) uint64 {
	b := append([]byte(s), 0)
	ptr := m.malloc(ctx, guestSize(len(b)))
	if !m.mod.Memory().Write(ptr, b) {
		panic("failed to write to mod.module.Memory()")
	}
	return uint64(ptr)
}

type wasmBytes []byte

func (b wasmBytes) encode(ctx context.Context, m *pooledModule) uint64 {
	ptr := m.malloc(ctx, guestSize(len(b)))
	if !m.mod.Memory().Write(ptr, b) {
		panic("failed to write to mod.module.Memory()")
	}
	return uint64(ptr)
}

type wasmStrings []string

func (b *wasmBytes) decode(m *pooledModule, val uint64) {
	if val != 0 {
		*b = readBytes(m, guestUint32(val))
	}
}

func readBytes(m *pooledModule, ptr uint32) []byte {
	size, ok := m.mod.Memory().ReadUint32Le(ptr)
	if !ok {
		panic("memory error")
	}
	if size == 0 {
		return []byte{} // non-nil so callers can tell empty from NULL
	}
	loc, ok := m.mod.Memory().ReadUint32Le(ptr + 4)
	if !ok {
		panic("memory error")
	}
	raw, ok := m.mod.Memory().Read(loc, size)
	if !ok {
		panic("memory error")
	}
	// Memory.Read returns a view of guest memory; copy it out before
	// the guest memory moves on.
	ret := make([]byte, size)
	copy(ret, raw)
	return ret
}

func (s wasmStrings) encode(ctx context.Context, m *pooledModule) uint64 {
	arrayPtr := m.malloc(ctx, guestSize((len(s)+1)*4))
	for i, str := range s {
		b := append([]byte(str), 0)
		ptr := m.malloc(ctx, guestSize(len(b)))
		if !m.mod.Memory().Write(ptr, b) {
			panic("failed to write to mod.module.Memory()")
		}
		if !m.mod.Memory().WriteUint32Le(arrayPtr+uint32(i*4), ptr) {
			panic("failed to write pointer to mod.module.Memory()")
		}
	}
	if !m.mod.Memory().WriteUint32Le(arrayPtr+guestSize(len(s)*4), 0) {
		panic("failed to write pointer to memory")
	}
	return uint64(arrayPtr)
}

func (s *wasmStrings) decode(m *pooledModule, val uint64) {
	if val != 0 {
		*s = readWasmStrings(m, guestUint32(val))
	}
}

func readWasmStrings(m *pooledModule, ptr uint32) []string {
	strs := []string{} // non-nil so callers can tell empty from NULL
	for {
		stringPtr, ok := m.mod.Memory().ReadUint32Le(ptr)
		if !ok {
			panic("memory error")
		}
		if stringPtr == 0 {
			break
		}
		strs = append(strs, readWasmString(m, stringPtr))
		ptr += 4
	}
	return strs
}

func readWasmString(m *pooledModule, ptr uint32) string {
	size := uint32(64)
	buf, ok := m.mod.Memory().Read(ptr, size)
	if !ok {
		panic("memory error")
	}
	if i := bytes.IndexByte(buf, 0); i >= 0 {
		return string(buf[:i])
	}
	for {
		next, ok := m.mod.Memory().Read(ptr+size, size)
		if !ok {
			panic("memory error")
		}
		if i := bytes.IndexByte(next, 0); i >= 0 {
			return string(append(buf, next[:i]...))
		}
		buf = append(buf, next...)
		size += size
	}
}

// wasmFileProperties mirrors the guest FileProperties struct returned by
// taglib_file_read_properties (field offsets follow the pinned fork's
// decode; the trailing image-metadata pointer is not needed here).
type wasmFileProperties struct {
	format        string
	innerCodec    string
	lengthMs      uint32
	channels      uint32
	sampleRate    uint32
	bitRate       uint32
	bitsPerSample uint32
}

func (f *wasmFileProperties) decode(m *pooledModule, val uint64) {
	if val == 0 {
		return
	}
	ptr := guestUint32(val)
	if formatPtr, _ := m.mod.Memory().ReadUint32Le(ptr); formatPtr != 0 {
		f.format = readWasmString(m, formatPtr)
	}
	if codecPtr, _ := m.mod.Memory().ReadUint32Le(ptr + 4); codecPtr != 0 {
		f.innerCodec = readWasmString(m, codecPtr)
	}
	f.lengthMs, _ = m.mod.Memory().ReadUint32Le(ptr + 8)
	f.channels, _ = m.mod.Memory().ReadUint32Le(ptr + 12)
	f.sampleRate, _ = m.mod.Memory().ReadUint32Le(ptr + 16)
	f.bitRate, _ = m.mod.Memory().ReadUint32Le(ptr + 20)
	f.bitsPerSample, _ = m.mod.Memory().ReadUint32Le(ptr + 24)
}

// readPropertiesPooled is taglib.ReadProperties on a pooled instance.
func readPropertiesPooled(ctx context.Context, path string) (AudioProperties, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return AudioProperties{}, fmt.Errorf("make path abs %w", err)
	}
	dir := filepath.Dir(path)
	var raw wasmFileProperties
	err = withPooledModule(ctx, dir, true, false, func(m *pooledModule) error {
		return m.call(ctx, "taglib_file_read_properties", &raw, wasmString(wasmPath(path)))
	})
	if err != nil {
		return AudioProperties{}, fmt.Errorf("call: %w", err)
	}
	return AudioProperties{
		Format:     raw.format,
		InnerCodec: raw.innerCodec,
		DurationMs: raw.lengthMs,
		Channels:   raw.channels,
		SampleRate: raw.sampleRate,
		BitRate:    raw.bitRate,
		BitDepth:   raw.bitsPerSample,
	}, nil
}

// wasmPath converts a host path to the guest path form WASI uses.
func wasmPath(p string) string {
	return filepath.ToSlash(p)
}

// readTagsPooled is taglib.ReadTags on a pooled instance.
func readTagsPooled(ctx context.Context, path string) (map[string][]string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("make path abs %w", err)
	}
	dir := filepath.Dir(path)
	var raw wasmStrings
	err = withPooledModule(ctx, dir, true, false, func(m *pooledModule) error {
		return m.call(ctx, "taglib_file_tags", &raw, wasmString(wasmPath(path)))
	})
	if err != nil {
		return nil, fmt.Errorf("call: %w", err)
	}
	if raw == nil {
		return nil, taglib.ErrInvalidFile
	}
	tags := map[string][]string{}
	for _, row := range raw {
		k, v, ok := strings.Cut(row, "\t")
		if !ok {
			continue
		}
		tags[k] = append(tags[k], v)
	}
	return tags, nil
}

// writeTagsPooled is taglib.WriteTags on a pooled instance. opts is the
// fork's WriteOption bitmask (0 or taglib.Clear).
func writeTagsPooled(ctx context.Context, path string, tags map[string][]string, opts uint8) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("make path abs %w", err)
	}
	dir := filepath.Dir(path)
	raw := make([]string, 0, len(tags))
	for k, vs := range tags {
		raw = append(raw, fmt.Sprintf("%s\t%s", k, strings.Join(vs, "\v")))
	}
	var out wasmBool
	err = withPooledModule(ctx, dir, false, false, func(m *pooledModule) error {
		return m.call(ctx, "taglib_file_write_tags", &out, wasmString(wasmPath(path)), wasmStrings(raw), wasmUint8(opts))
	})
	if err != nil {
		return fmt.Errorf("call: %w", err)
	}
	if !out {
		return taglib.ErrSavingFile
	}
	return nil
}

// writeImagePooled is taglib.WriteImage (front cover at index 0) on a
// pooled instance. The instance is discarded afterwards: encoding mallocs
// the whole image guest-side, which a reused instance would retain.
func writeImagePooled(ctx context.Context, path string, image []byte) error {
	mimeType := detectImageMIME(image)
	path, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("make path abs %w", err)
	}
	dir := filepath.Dir(path)
	var out wasmBool
	err = withPooledModule(ctx, dir, false, true, func(m *pooledModule) error {
		return m.call(ctx, "taglib_file_write_image", &out,
			wasmString(wasmPath(path)), wasmBytes(image), wasmInt(len(image)), wasmInt(0),
			wasmString("Front Cover"), wasmString("Added by go-taglib"), wasmString(mimeType))
	})
	if err != nil {
		return fmt.Errorf("call: %w", err)
	}
	if !out {
		return taglib.ErrSavingFile
	}
	return nil
}

// readImagePooled is taglib.ReadImage (front cover at index 0) on a
// pooled instance. It returns an empty slice when the file has no image.
func readImagePooled(ctx context.Context, path string) ([]byte, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("make path abs %w", err)
	}
	dir := filepath.Dir(path)
	var img wasmBytes
	err = withPooledModule(ctx, dir, true, false, func(m *pooledModule) error {
		return m.call(ctx, "taglib_file_read_image", &img, wasmString(wasmPath(path)), wasmInt(0))
	})
	if err != nil {
		return nil, fmt.Errorf("call: %w", err)
	}
	return []byte(img), nil
}

// detectImageMIME identifies an image by magic bytes. Adapted from the
// standard library's sniffing table via the fork.
func detectImageMIME(data []byte) string {
	if len(data) < 2 {
		return ""
	}
	switch {
	case len(data) >= 4 && bytes.Equal(data[:4], []byte("\x00\x00\x01\x00")):
		return "image/x-icon"
	case len(data) >= 4 && bytes.Equal(data[:4], []byte("\x00\x00\x02\x00")):
		return "image/x-icon"
	case bytes.HasPrefix(data, []byte("BM")):
		return "image/bmp"
	case bytes.HasPrefix(data, []byte("GIF87a")):
		return "image/gif"
	case bytes.HasPrefix(data, []byte("GIF89a")):
		return "image/gif"
	case len(data) >= 8 && bytes.Equal(data[:8], []byte("\x89PNG\x0D\x0A\x1A\x0A")):
		return "image/png"
	case len(data) >= 3 && bytes.Equal(data[:3], []byte("\xFF\xD8\xFF")):
		return "image/jpeg"
	case len(data) >= 14 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:14], []byte("WEBPVP")):
		return "image/webp"
	default:
		return ""
	}
}
