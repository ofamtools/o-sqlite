package sqlite

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash"
	"math"

	"ofam.dev/o-sqlite/subsystems/values"
)

func compareRowKeys(left, right *diffCursor) int {
	for i, term := range left.order.terms {
		a := left.buffer[left.keyPositions[i]]
		b := right.buffer[right.keyPositions[i]]
		order := compareDiffValue(a, b, term.collation)
		if term.typed && order == 0 && a != nil {
			// ORDER BY typeof(column) breaks ties between INTEGER and REAL.
			order = cmp.Compare(diffStorageType(a), diffStorageType(b))
		}
		if order != 0 {
			if term.desc {
				return -order
			}
			return order
		}
	}
	return 0
}

// compareDiffValue follows SQLite's ordering of its five storage classes.
// The scan selects expressions so SQLite declared types do not alter them.
func compareDiffValue(a, b any, collation string) int {
	if order := cmp.Compare(diffStorageRank(a), diffStorageRank(b)); order != 0 {
		return order
	}
	switch left := a.(type) {
	case int64:
		switch right := b.(type) {
		case int64:
			return cmp.Compare(left, right)
		case float64:
			return compareDiffIntReal(left, right)
		}
	case float64:
		switch right := b.(type) {
		case float64:
			return cmp.Compare(left, right)
		case int64:
			return -compareDiffIntReal(right, left)
		}
	case string:
		return compareDiffText(left, b.(string), collation)
	case []byte:
		return bytes.Compare(left, b.([]byte))
	}
	return 0
}

func diffStorageRank(value any) int {
	switch value.(type) {
	case int64, float64:
		return 1
	case string:
		return 2
	case []byte:
		return 3
	default:
		return 0
	}
}

func diffStorageType(value any) string {
	switch value.(type) {
	case int64:
		return "integer"
	case float64:
		return "real"
	case string:
		return "text"
	case []byte:
		return "blob"
	default:
		return "null"
	}
}

// Comparing via float64(int64) would round integers above 2^53 and could
// accidentally pair two distinct SQLite keys.
func compareDiffIntReal(integer int64, real float64) int {
	if real < -0x1p63 {
		return 1
	}
	if real >= 0x1p63 {
		return -1
	}
	if whole := int64(real); whole != integer {
		return cmp.Compare(integer, whole)
	}
	return cmp.Compare(float64(integer), real)
}

func sameDiffValue(a, b any) bool {
	switch a := a.(type) {
	case nil:
		return b == nil
	case int64:
		right, ok := b.(int64)
		return ok && a == right
	case float64:
		right, ok := b.(float64)
		return ok && a == right
	case string:
		right, ok := b.(string)
		return ok && a == right
	case []byte:
		right, ok := b.([]byte)
		return ok && bytes.Equal(a, right)
	default:
		return false
	}
}

func fullRowKey(cursor *diffCursor) string {
	digest := sha256.New()
	for i, term := range cursor.order.terms {
		hashDiffBytes(digest, []byte(values.IdentifierKey(term.name)))
		value := cursor.buffer[cursor.keyPositions[i]]
		hashDiffBytes(digest, []byte(diffStorageType(value)))
		switch value := value.(type) {
		case int64:
			hashDiffBytes(digest, binary.LittleEndian.AppendUint64(nil, uint64(value)))
		case float64:
			// SQLite comparison treats negative and positive zero as equal.
			if value == 0 {
				value = 0
			}
			hashDiffBytes(digest, binary.LittleEndian.AppendUint64(nil, math.Float64bits(value)))
		case string:
			hashDiffBytes(digest, []byte(value))
		case []byte:
			hashDiffBytes(digest, value)
		}
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func hashDiffBytes(digest hash.Hash, value []byte) {
	var prefix [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(prefix[:], uint64(len(value)))
	_, _ = digest.Write(prefix[:n])
	_, _ = digest.Write(value)
}
