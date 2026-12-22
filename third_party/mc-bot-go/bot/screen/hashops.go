package screen

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
	"reflect"
	"sort"
	"sync/atomic"
	"unicode/utf16"

	pk "github.com/Tnze/go-mc/net/packet"
	"github.com/google/uuid"
	basetypes1211 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.1/basetypes"
	basetypes12110 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.10/basetypes"
	basetypes12111 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.11/basetypes"
	basetypes1212 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.2/basetypes"
	basetypes1213 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.3/basetypes"
	basetypes1214 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.4/basetypes"
	basetypes1215 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.5/basetypes"
	basetypes1216 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.6/basetypes"
	basetypes1217 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.7/basetypes"
	basetypes1218 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.8/basetypes"
	basetypes1219 "github.com/reallyoldfogie/mc-protocol-go/data/1.21.9/basetypes"
	basetypes261 "github.com/reallyoldfogie/mc-protocol-go/data/26.1/basetypes"
	"github.com/reallyoldfogie/mc-protocol-go/models"
)

const (
	hashTagEmpty          = 1
	hashTagMapStart       = 2
	hashTagMapEnd         = 3
	hashTagListStart      = 4
	hashTagListEnd        = 5
	hashTagByte           = 6
	hashTagShort          = 7
	hashTagInt            = 8
	hashTagLong           = 9
	hashTagFloat          = 10
	hashTagDouble         = 11
	hashTagString         = 12
	hashTagBoolean        = 13
	hashTagByteArrayStart = 14
	hashTagByteArrayEnd   = 15
	hashTagIntArrayStart  = 16
	hashTagIntArrayEnd    = 17
	hashTagLongArrayStart = 18
	hashTagLongArrayEnd   = 19
)

// The slot component name<->ID tables are version-dependent - and not
// just across the pre/post-1.21.5 Slot/HashedSlot wire-format switch in
// screen.go. Component registration order (what assigns each component its
// numeric ID) has drifted at nearly every version boundary actually
// checked: 1.21.1 -> 1.21.2, 1.21.4 -> 1.21.5, 1.21.10 -> 1.21.11, and
// 1.21.11 -> 26.1 all renumber at least one component; only 1.21.2-1.21.4
// and 1.21.5-1.21.10 happen to share an identical table within themselves.
// This file used to bucket every post-1.21.5 version under 1.21.5's own
// table (and every pre-1.21.5 version under 1.21.1's) as a representative-
// version approximation - live-confirmed wrong for 1.21.11 specifically
// (ID 65 means lodestone_tracker there, pot_decorations under 1.21.5's
// table) - see docs/bugs/mc-bot-go-post-hash-component-table-drift.md in
// mc-agent (git-ignored, local to that repo) for how this was found. Fixed
// here by building one real table per MC version mc-protocol-go generates
// data for, selected by the exact version string
// (SetCurrentSlotComponentVersion), the same key NewManager already passes
// to models.SetCurrentNBTVersion - not a new, separate selection mechanism.
var componentTablesByVersion = map[string]componentTable{
	"1.21.1":  newComponentTable(basetypes1211.SlotComponentTypeMappings),
	"1.21.2":  newComponentTable(basetypes1212.SlotComponentTypeMappings),
	"1.21.3":  newComponentTable(basetypes1213.SlotComponentTypeMappings),
	"1.21.4":  newComponentTable(basetypes1214.SlotComponentTypeMappings),
	"1.21.5":  newComponentTable(basetypes1215.SlotComponentTypeMappings),
	"1.21.6":  newComponentTable(basetypes1216.SlotComponentTypeMappings),
	"1.21.7":  newComponentTable(basetypes1217.SlotComponentTypeMappings),
	"1.21.8":  newComponentTable(basetypes1218.SlotComponentTypeMappings),
	"1.21.9":  newComponentTable(basetypes1219.SlotComponentTypeMappings),
	"1.21.10": newComponentTable(basetypes12110.SlotComponentTypeMappings),
	"1.21.11": newComponentTable(basetypes12111.SlotComponentTypeMappings),
	"26.1":    newComponentTable(basetypes261.SlotComponentTypeMappings),
}

// defaultComponentTableVersion is used when no version has been selected
// (SetCurrentSlotComponentVersion never called, or called with a version
// string componentTablesByVersion doesn't recognize) - e.g. tests that
// construct a Slot directly with no manager involved. Matches this
// package's original, pre-per-version-table default (the 1.21.5-era
// table) so unrelated existing callers keep seeing the same IDs/names they
// always have.
const defaultComponentTableVersion = "1.21.5"

// currentSlotComponentVersion selects which entry of componentTablesByVersion
// componentTypeID/componentTypeName use. Mirrors mc-protocol-go/models.
// SetCurrentNBTVersion's own atomic.Pointer[string] + nil-means-default
// pattern exactly, for the same reason and using the same process-wide,
// not-request-scoped tradeoff: see the "Known limitation" note for Phase 2
// in docs/plans/version-awareness-gaps.md.
var currentSlotComponentVersion atomic.Pointer[string]

// SetCurrentSlotComponentVersion selects the exact MC version string whose
// own SlotComponentTypeMappings componentTypeID/componentTypeName (and
// therefore Slot.WriteTo/ReadFrom) use. NewManager calls this with the same
// packetMgr.Name() value it already passes to models.SetCurrentNBTVersion,
// so it tracks whatever version this manager's packetMgr reports.
func SetCurrentSlotComponentVersion(version string) {
	currentSlotComponentVersion.Store(&version)
}

func currentComponentTable() componentTable {
	if v := currentSlotComponentVersion.Load(); v != nil {
		if table, ok := componentTablesByVersion[*v]; ok {
			return table
		}
	}
	return componentTablesByVersion[defaultComponentTableVersion]
}

// IsKnownSlotComponentVersion reports whether version has its own entry in
// componentTablesByVersion, as opposed to silently falling back to
// defaultComponentTableVersion (currentComponentTable's own behavior for
// an unset or unrecognized version - deliberately non-fatal there, since a
// caller mid-connection has no good fallback). Exported so a caller that
// maintains its own list of supported MC versions - e.g. mc-agent's
// models.FullStandardVersionTests, one entry per handler_versions
// package - can assert every version it supports also has a real table
// here, rather than finding out live that a newly added version silently
// fell back to the default (see
// docs/bugs/mc-bot-go-post-hash-component-table-drift.md in mc-agent,
// git-ignored, local to that repo, for how that happened once already).
func IsKnownSlotComponentVersion(version string) bool {
	_, ok := componentTablesByVersion[version]
	return ok
}

// componentTable is one MC version's own slot-component name<->ID mapping,
// built once from that version's generated basetypes.SlotComponentTypeMappings.
type componentTable struct {
	idToName map[int32]string
	nameToID map[string]int32
}

func newComponentTable(mappings map[int64]string) componentTable {
	return componentTable{
		idToName: buildComponentTypeIDToName(mappings),
		nameToID: buildComponentTypeNameToID(mappings),
	}
}

func buildComponentTypeNameToID(mappings map[int64]string) map[string]int32 {
	m := make(map[string]int32, len(mappings))
	for id, name := range mappings {
		m[name] = int32(id)
	}
	return m
}

func buildComponentTypeIDToName(mappings map[int64]string) map[int32]string {
	m := make(map[int32]string, len(mappings))
	for id, name := range mappings {
		m[int32(id)] = name
	}
	return m
}

func componentTypeID(name string) (int32, bool) {
	id, ok := currentComponentTable().nameToID[name]
	return id, ok
}

func componentTypeName(id int32) (string, bool) {
	name, ok := currentComponentTable().idToName[id]
	return name, ok
}

// ComponentTypeName resolves a Slot/HashedSlot component's version-
// dependent numeric type ID (the same ID Slot.ReadFrom stores into its own
// SlotComponent.Type, and that models.ItemComponent.Type then carries past
// this package's boundary) back to its stable string name (e.g.
// "lodestone_tracker" - no "minecraft:" prefix, matching
// basetypes.SlotComponentTypeMappings' own convention), using whichever
// per-version table SetCurrentSlotComponentVersion last selected for this
// process. Exported so a caller outside this package - mc-agent's own
// agent package, decoding one specific named component off an already-read
// ItemStack.Components list (docs/plans/27-stealth-avoidance-task-kind.md
// gap 4, local to mc-rsi-trainer and untracked) - can resolve a numeric
// type ID without duplicating this package's own version-aware table
// selection.
func ComponentTypeName(id int32) (string, bool) {
	return componentTypeName(id)
}

// ComponentTypeID is ComponentTypeName's inverse - resolves a component's
// stable string name to its version-dependent numeric type ID under
// whichever per-version table is currently selected. Exported for the
// same reason ComponentTypeName is: a caller outside this package that
// needs to construct or recognize a specific named component (e.g. a
// test fixture, or ComponentTypeName's own counterpart check) without
// duplicating this package's own table selection.
func ComponentTypeID(name string) (int32, bool) {
	return componentTypeID(name)
}

type hashCode struct {
	value uint32
}

func (h hashCode) bytes() [4]byte {
	var out [4]byte
	binary.BigEndian.PutUint32(out[:], h.value)
	return out
}

func (h hashCode) padToLong() uint64 {
	return uint64(h.value)
}

type hashOps struct {
	table *crc32.Table
}

func newHashOps() hashOps {
	return hashOps{table: crc32.MakeTable(crc32.Castagnoli)}
}

func (h hashOps) checksum(parts ...[]byte) hashCode {
	hasher := crc32.New(h.table)
	for _, part := range parts {
		if len(part) > 0 {
			_, _ = hasher.Write(part)
		}
	}
	return hashCode{value: hasher.Sum32()}
}

func (h hashOps) empty() hashCode {
	return h.checksum([]byte{hashTagEmpty})
}

func (h hashOps) createBoolean(value bool) hashCode {
	if value {
		return h.checksum([]byte{hashTagBoolean, 1})
	}
	return h.checksum([]byte{hashTagBoolean, 0})
}

func (h hashOps) createByte(value int8) hashCode {
	return h.checksum([]byte{hashTagByte, byte(value)})
}

func (h hashOps) createShort(value int16) hashCode {
	buf := []byte{hashTagShort, 0, 0}
	binary.LittleEndian.PutUint16(buf[1:], uint16(value))
	return h.checksum(buf)
}

func (h hashOps) createInt(value int32) hashCode {
	buf := []byte{hashTagInt, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(buf[1:], uint32(value))
	return h.checksum(buf)
}

func (h hashOps) createLong(value int64) hashCode {
	buf := make([]byte, 1+8)
	buf[0] = hashTagLong
	binary.LittleEndian.PutUint64(buf[1:], uint64(value))
	return h.checksum(buf)
}

func (h hashOps) createFloat(value float32) hashCode {
	buf := make([]byte, 1+4)
	buf[0] = hashTagFloat
	binary.LittleEndian.PutUint32(buf[1:], math.Float32bits(value))
	return h.checksum(buf)
}

func (h hashOps) createDouble(value float64) hashCode {
	buf := make([]byte, 1+8)
	buf[0] = hashTagDouble
	binary.LittleEndian.PutUint64(buf[1:], math.Float64bits(value))
	return h.checksum(buf)
}

func (h hashOps) createString(value string) hashCode {
	utf16Vals := utf16.Encode([]rune(value))
	buf := make([]byte, 1+4+2*len(utf16Vals))
	buf[0] = hashTagString
	binary.LittleEndian.PutUint32(buf[1:], uint32(len(utf16Vals)))
	offset := 5
	for _, v := range utf16Vals {
		binary.LittleEndian.PutUint16(buf[offset:], v)
		offset += 2
	}
	return h.checksum(buf)
}

func (h hashOps) createByteList(values []byte) hashCode {
	start := []byte{hashTagByteArrayStart}
	end := []byte{hashTagByteArrayEnd}
	return h.checksum(start, values, end)
}

func (h hashOps) createIntList(values []int32) hashCode {
	buf := make([]byte, 1+len(values)*4+1)
	buf[0] = hashTagIntArrayStart
	offset := 1
	for _, v := range values {
		binary.LittleEndian.PutUint32(buf[offset:], uint32(v))
		offset += 4
	}
	buf[offset] = hashTagIntArrayEnd
	return h.checksum(buf)
}

func (h hashOps) createLongList(values []int64) hashCode {
	buf := make([]byte, 1+len(values)*8+1)
	buf[0] = hashTagLongArrayStart
	offset := 1
	for _, v := range values {
		binary.LittleEndian.PutUint64(buf[offset:], uint64(v))
		offset += 8
	}
	buf[offset] = hashTagLongArrayEnd
	return h.checksum(buf)
}

func (h hashOps) createList(values []hashCode) hashCode {
	buf := make([]byte, 0, 2+len(values)*4)
	buf = append(buf, hashTagListStart)
	for _, val := range values {
		bytes := val.bytes()
		buf = append(buf, bytes[:]...)
	}
	buf = append(buf, hashTagListEnd)
	return h.checksum(buf)
}

func (h hashOps) createMap(values []hashEntry) hashCode {
	sort.Slice(values, func(i, j int) bool {
		if values[i].key.padToLong() == values[j].key.padToLong() {
			return values[i].value.padToLong() < values[j].value.padToLong()
		}
		return values[i].key.padToLong() < values[j].key.padToLong()
	})
	buf := make([]byte, 0, 2+len(values)*8)
	buf = append(buf, hashTagMapStart)
	for _, entry := range values {
		keyBytes := entry.key.bytes()
		valueBytes := entry.value.bytes()
		buf = append(buf, keyBytes[:]...)
		buf = append(buf, valueBytes[:]...)
	}
	buf = append(buf, hashTagMapEnd)
	return h.checksum(buf)
}

type hashEntry struct {
	key   hashCode
	value hashCode
}

func componentHash(value any) (int32, error) {
	ops := newHashOps()
	hash, err := hashValue(ops, value)
	if err != nil {
		return 0, err
	}
	return int32(hash.value), nil
}

func hashValue(ops hashOps, value any) (hashCode, error) {
	if value == nil {
		return ops.empty(), nil
	}

	if hash, ok, err := hashOption(ops, value); ok {
		return hash, err
	}

	switch v := value.(type) {
	case hashCode:
		return v, nil
	case pk.Boolean:
		return ops.createBoolean(bool(v)), nil
	case bool:
		return ops.createBoolean(v), nil
	case pk.Byte:
		return ops.createByte(int8(v)), nil
	case pk.UnsignedByte:
		return ops.createByte(int8(v)), nil
	case pk.Short:
		return ops.createShort(int16(v)), nil
	case pk.UnsignedShort:
		return ops.createShort(int16(v)), nil
	case pk.Int:
		return ops.createInt(int32(v)), nil
	case pk.VarInt:
		return ops.createInt(int32(v)), nil
	case pk.Long:
		return ops.createLong(int64(v)), nil
	case pk.VarLong:
		return ops.createLong(int64(v)), nil
	case pk.Float:
		return ops.createFloat(float32(v)), nil
	case pk.Double:
		return ops.createDouble(float64(v)), nil
	case pk.String:
		return ops.createString(string(v)), nil
	case string:
		return ops.createString(v), nil
	case pk.ByteArray:
		return ops.createByteList([]byte(v)), nil
	case []byte:
		return ops.createByteList(v), nil
	case []int8:
		return ops.createByteList(int8SliceToBytes(v)), nil
	case []int32:
		return ops.createIntList(v), nil
	case []int64:
		return ops.createLongList(v), nil
	case uuid.UUID:
		return ops.createByteList(v[:]), nil
	case models.AnonymousNBT:
		return hashNBTValue(ops, v.Value)
	case *models.AnonymousNBT:
		if v == nil {
			return ops.empty(), nil
		}
		return hashNBTValue(ops, v.Value)
	case models.NBTField:
		return hashNBTValue(ops, v.Value)
	case *models.NBTField:
		if v == nil {
			return ops.empty(), nil
		}
		return hashNBTValue(ops, v.Value)
	case models.NBTValue:
		return hashNBTValue(ops, v)
	}

	if entryHashes, ok := mapHashEntries(ops, value); ok {
		return ops.createMap(entryHashes), nil
	}

	if listHashes, ok := sliceHashValues(ops, value); ok {
		return ops.createList(listHashes), nil
	}

	rv := reflect.ValueOf(value)
	if rv.Kind() == reflect.Pointer && !rv.IsNil() {
		return hashValue(ops, rv.Elem().Interface())
	}

	return ops.empty(), fmt.Errorf("unsupported hash component value: %T", value)
}

func hashOption(ops hashOps, value any) (hashCode, bool, error) {
	rv := reflect.ValueOf(value)
	if !rv.IsValid() {
		return ops.empty(), false, nil
	}
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return ops.empty(), false, nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return ops.empty(), false, nil
	}

	hasField := rv.FieldByName("Has")
	valField := rv.FieldByName("Val")
	if !hasField.IsValid() || !valField.IsValid() {
		return ops.empty(), false, nil
	}

	hasValue := false
	switch hasField.Kind() {
	case reflect.Bool:
		hasValue = hasField.Bool()
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uint:
		hasValue = hasField.Uint() != 0
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Int:
		hasValue = hasField.Int() != 0
	default:
		return ops.empty(), false, nil
	}

	if !hasValue {
		return ops.empty(), true, nil
	}

	if valField.Kind() == reflect.Pointer {
		if valField.IsNil() {
			return ops.empty(), true, fmt.Errorf("option value is nil")
		}
		hash, err := hashValue(ops, valField.Elem().Interface())
		return hash, true, err
	}
	hash, err := hashValue(ops, valField.Interface())
	return hash, true, err
}

func mapHashEntries(ops hashOps, value any) ([]hashEntry, bool) {
	rv := reflect.ValueOf(value)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, false
		}
		rv = rv.Elem()
	}
	if rv.Kind() == reflect.Map {
		if rv.Type().Key().Kind() != reflect.String {
			return nil, false
		}
		entries := make([]hashEntry, 0, rv.Len())
		iter := rv.MapRange()
		for iter.Next() {
			key := iter.Key().String()
			valueHash, err := hashValue(ops, iter.Value().Interface())
			if err != nil {
				return nil, false
			}
			entries = append(entries, hashEntry{
				key:   ops.createString(key),
				value: valueHash,
			})
		}
		return entries, true
	}

	if rv.Kind() != reflect.Struct {
		return nil, false
	}

	entries := make([]hashEntry, 0, rv.NumField())
	rt := rv.Type()
	for i := 0; i < rv.NumField(); i++ {
		field := rt.Field(i)
		if field.PkgPath != "" {
			continue
		}
		key := toLowerSnake(field.Name)
		fieldValue := rv.Field(i)
		if present, unwrapped, ok, err := unwrapOptionValue(fieldValue); ok {
			if err != nil {
				return nil, false
			}
			if !present {
				continue
			}
			fieldValue = unwrapped
		}
		valueHash, err := hashValue(ops, fieldValue.Interface())
		if err != nil {
			return nil, false
		}
		entries = append(entries, hashEntry{
			key:   ops.createString(key),
			value: valueHash,
		})
	}
	if len(entries) == 0 {
		return nil, false
	}
	return entries, true
}

func unwrapOptionValue(value reflect.Value) (present bool, unwrapped reflect.Value, ok bool, err error) {
	rv := value
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return false, reflect.Value{}, false, nil
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return false, reflect.Value{}, false, nil
	}

	hasField := rv.FieldByName("Has")
	valField := rv.FieldByName("Val")
	if !hasField.IsValid() || !valField.IsValid() {
		return false, reflect.Value{}, false, nil
	}

	hasValue := false
	switch hasField.Kind() {
	case reflect.Bool:
		hasValue = hasField.Bool()
	case reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uint:
		hasValue = hasField.Uint() != 0
	case reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Int:
		hasValue = hasField.Int() != 0
	default:
		return false, reflect.Value{}, false, nil
	}

	if !hasValue {
		return false, reflect.Value{}, true, nil
	}

	if valField.Kind() == reflect.Pointer {
		if valField.IsNil() {
			return false, reflect.Value{}, true, fmt.Errorf("option value is nil")
		}
		return true, valField.Elem(), true, nil
	}
	return true, valField, true, nil
}

func sliceHashValues(ops hashOps, value any) ([]hashCode, bool) {
	rv := reflect.ValueOf(value)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, false
		}
		rv = rv.Elem()
	}

	if rv.Kind() == reflect.Slice || rv.Kind() == reflect.Array {
		values := make([]hashCode, 0, rv.Len())
		for i := 0; i < rv.Len(); i++ {
			valueHash, err := hashValue(ops, rv.Index(i).Interface())
			if err != nil {
				return nil, false
			}
			values = append(values, valueHash)
		}
		return values, true
	}

	aryField := rv.FieldByName("Ary")
	if aryField.IsValid() {
		inner := aryField.FieldByName("Ary")
		if inner.IsValid() {
			sliceVal := inner
			if sliceVal.Kind() == reflect.Pointer {
				if sliceVal.IsNil() {
					return []hashCode{}, true
				}
				sliceVal = sliceVal.Elem()
			}
			if sliceVal.Kind() == reflect.Slice {
				values := make([]hashCode, 0, sliceVal.Len())
				for i := 0; i < sliceVal.Len(); i++ {
					valueHash, err := hashValue(ops, sliceVal.Index(i).Interface())
					if err != nil {
						return nil, false
					}
					values = append(values, valueHash)
				}
				return values, true
			}
		}
	}

	return nil, false
}

func hashNBTValue(ops hashOps, value any) (hashCode, error) {
	if value == nil {
		return ops.empty(), nil
	}
	switch v := value.(type) {
	case *models.NBTCompound:
		if v == nil {
			return ops.empty(), nil
		}
		return hashNBTCompound(ops, *v)
	case models.NBTCompound:
		return hashNBTCompound(ops, v)
	case *models.NBTList:
		if v == nil {
			return ops.empty(), nil
		}
		return hashNBTList(ops, *v)
	case models.NBTList:
		return hashNBTList(ops, v)
	case *models.NBTByte:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createByte(v.Value), nil
	case models.NBTByte:
		return ops.createByte(v.Value), nil
	case *models.NBTShort:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createShort(v.Value), nil
	case models.NBTShort:
		return ops.createShort(v.Value), nil
	case *models.NBTInt:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createInt(v.Value), nil
	case models.NBTInt:
		return ops.createInt(v.Value), nil
	case *models.NBTLong:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createLong(v.Value), nil
	case models.NBTLong:
		return ops.createLong(v.Value), nil
	case *models.NBTFloat:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createFloat(v.Value), nil
	case models.NBTFloat:
		return ops.createFloat(v.Value), nil
	case *models.NBTDouble:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createDouble(v.Value), nil
	case models.NBTDouble:
		return ops.createDouble(v.Value), nil
	case *models.NBTString:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createString(v.Value), nil
	case models.NBTString:
		return ops.createString(v.Value), nil
	case *models.NBTByteArray:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createByteList(int8SliceToBytes(v.Value)), nil
	case models.NBTByteArray:
		return ops.createByteList(int8SliceToBytes(v.Value)), nil
	case *models.NBTIntArray:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createIntList(v.Value), nil
	case models.NBTIntArray:
		return ops.createIntList(v.Value), nil
	case *models.NBTLongArray:
		if v == nil {
			return ops.empty(), nil
		}
		return ops.createLongList(v.Value), nil
	case models.NBTLongArray:
		return ops.createLongList(v.Value), nil
	case models.NBTValue:
		return hashNBTValue(ops, any(v))
	}
	return ops.empty(), fmt.Errorf("unsupported NBT value type: %T", value)
}

func hashNBTCompound(ops hashOps, compound models.NBTCompound) (hashCode, error) {
	entries := make([]hashEntry, 0, len(compound.Tags))
	for _, tag := range compound.Tags {
		valueHash, err := hashNBTValue(ops, tag.Value)
		if err != nil {
			return ops.empty(), err
		}
		entries = append(entries, hashEntry{
			key:   ops.createString(tag.Name),
			value: valueHash,
		})
	}
	return ops.createMap(entries), nil
}

func hashNBTList(ops hashOps, list models.NBTList) (hashCode, error) {
	values := make([]hashCode, 0, len(list.Values))
	for _, v := range list.Values {
		valueHash, err := hashNBTValue(ops, v)
		if err != nil {
			return ops.empty(), err
		}
		values = append(values, valueHash)
	}
	return ops.createList(values), nil
}

func int8SliceToBytes(values []int8) []byte {
	out := make([]byte, len(values))
	for i, v := range values {
		out[i] = byte(v)
	}
	return out
}

func toLowerSnake(name string) string {
	var out []rune
	for i, r := range name {
		if i > 0 && r >= 'A' && r <= 'Z' {
			prev := rune(name[i-1])
			if prev >= 'a' && prev <= 'z' {
				out = append(out, '_')
			}
		}
		if r >= 'A' && r <= 'Z' {
			r = r - 'A' + 'a'
		}
		out = append(out, r)
	}
	return string(out)
}
