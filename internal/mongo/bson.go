package mongo

import (
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"dbtop/internal/grid"

	"go.mongodb.org/mongo-driver/v2/bson"
)

// 서버가 준 BSON 문서를 *grid.Doc으로 바꾸고, relaxed extended JSON으로 표시한다.
//
// 값의 타입: *grid.Doc, []any, int64(int32 포함), float64, bool, string, time.Time(UTC), nil.
// 그 밖의 BSON 타입(ObjectID, Binary, Timestamp…)은 드라이버 타입 그대로 둔다.

func toDoc(raw bson.Raw) (*grid.Doc, error) {
	elems, err := raw.Elements()
	if err != nil {
		return nil, err
	}
	d := grid.NewDoc()
	for _, e := range elems {
		v, err := toValue(e.Value())
		if err != nil {
			return nil, err
		}
		d.Set(e.Key(), v)
	}
	return d, nil
}

func toValue(v bson.RawValue) (any, error) {
	switch v.Type {
	case bson.TypeEmbeddedDocument:
		return toDoc(v.Document())
	case bson.TypeArray:
		vals, err := v.Array().Values()
		if err != nil {
			return nil, err
		}
		out := make([]any, len(vals))
		for i, x := range vals {
			if out[i], err = toValue(x); err != nil {
				return nil, err
			}
		}
		return out, nil
	case bson.TypeInt32:
		return int64(v.Int32()), nil
	case bson.TypeInt64:
		return v.Int64(), nil
	case bson.TypeDouble:
		return v.Double(), nil
	case bson.TypeBoolean:
		return v.Boolean(), nil
	case bson.TypeString:
		return strings.ToValidUTF8(v.StringValue(), "�"), nil
	case bson.TypeDateTime:
		return time.UnixMilli(v.DateTime()).UTC(), nil
	case bson.TypeNull, bson.TypeUndefined:
		return nil, nil
	}
	var out any
	err := v.Unmarshal(&out)
	return out, err
}

// toBSON은 toDoc의 반대다 (서버로 다시 보낼 lsid 등).
func toBSON(v any) any {
	switch x := v.(type) {
	case *grid.Doc:
		d := bson.D{}
		for _, k := range x.Keys() {
			d = append(d, bson.E{Key: k, Value: toBSON(x.Get(k))})
		}
		return d
	case []any:
		a := make(bson.A, len(x))
		for i, e := range x {
			a[i] = toBSON(e)
		}
		return a
	}
	return v
}

// truthy는 BSON의 참: bool 또는 0이 아닌 숫자.
func truthy(d *grid.Doc, path ...string) bool { return d.Num(path...) != 0 }

// str은 문자열 값이다. 문자열이 아니면 압축 표기, 없으면 "".
func str(d *grid.Doc, path ...string) string {
	if v := d.Get(path...); v != nil {
		return compact(v)
	}
	return ""
}

// compact는 값을 한 줄로 표현한다: 문자열은 그대로, 바이너리는 16진수, 나머지는 압축 JSON.
func compact(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case bson.Binary:
		return hex.EncodeToString(x.Data)
	}
	var b strings.Builder
	writeJSON(&b, v, "", false)
	return b.String()
}

// pretty는 상세 팝업용 여러 줄 JSON이다.
func pretty(d *grid.Doc) string {
	var b strings.Builder
	writeJSON(&b, d, "\n", true)
	return b.String()
}

// writeJSON의 nl은 여러 줄로 쓸 때의 줄바꿈과 현재 들여쓰기다.
func writeJSON(b *strings.Builder, v any, nl string, multi bool) {
	list := func(open, end string, n int, item func(i int, nl string)) {
		b.WriteString(open)
		inner := nl + "  "
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			if multi {
				b.WriteString(inner)
			}
			item(i, inner)
		}
		if multi && n > 0 {
			b.WriteString(nl)
		}
		b.WriteString(end)
	}
	key := func(k string) {
		writeString(b, k)
		b.WriteByte(':')
		if multi {
			b.WriteByte(' ')
		}
	}
	switch x := v.(type) {
	case nil:
		b.WriteString("null")
	case bool:
		b.WriteString(strconv.FormatBool(x))
	case string:
		writeString(b, x)
	case int64:
		b.WriteString(strconv.FormatInt(x, 10))
	case int32:
		b.WriteString(strconv.FormatInt(int64(x), 10))
	case int:
		b.WriteString(strconv.Itoa(x))
	case float64:
		switch {
		case math.IsNaN(x):
			writeJSON(b, grid.D("$numberDouble", "NaN"), nl, multi)
		case math.IsInf(x, 0):
			writeJSON(b, grid.D("$numberDouble", grid.When(x < 0, "-")+"Infinity"), nl, multi)
		default:
			b.WriteString(grid.Compact(x))
		}
	case time.Time:
		if y := x.Year(); y < 1970 || y > 9999 {
			writeJSON(b, grid.D("$date", grid.D("$numberLong", strconv.FormatInt(x.UnixMilli(), 10))), nl, multi)
			return
		}
		layout := "2006-01-02T15:04:05Z"
		if x.Nanosecond() != 0 {
			layout = "2006-01-02T15:04:05.000Z"
		}
		writeJSON(b, grid.D("$date", x.Format(layout)), nl, multi)
	case *grid.Doc:
		keys := x.Keys()
		list("{", "}", len(keys), func(i int, nl string) { key(keys[i]); writeJSON(b, x.Get(keys[i]), nl, multi) })
	case bson.D:
		list("{", "}", len(x), func(i int, nl string) { key(x[i].Key); writeJSON(b, x[i].Value, nl, multi) })
	case []any:
		list("[", "]", len(x), func(i int, nl string) { writeJSON(b, x[i], nl, multi) })
	case bson.A:
		writeJSON(b, []any(x), nl, multi)
	case bson.ObjectID:
		writeJSON(b, grid.D("$oid", x.Hex()), nl, multi)
	case bson.Binary:
		writeJSON(b, grid.D("$binary", grid.D("base64", base64.StdEncoding.EncodeToString(x.Data), "subType", fmt.Sprintf("%02x", x.Subtype))), nl, multi)
	case bson.Timestamp:
		writeJSON(b, grid.D("$timestamp", grid.D("t", int64(x.T), "i", int64(x.I))), nl, multi)
	case bson.Decimal128:
		writeJSON(b, grid.D("$numberDecimal", x.String()), nl, multi)
	case bson.Regex:
		writeJSON(b, grid.D("$regularExpression", grid.D("pattern", x.Pattern, "options", x.Options)), nl, multi)
	case bson.JavaScript:
		writeJSON(b, grid.D("$code", string(x)), nl, multi)
	case bson.MinKey:
		writeJSON(b, grid.D("$minKey", int64(1)), nl, multi)
	case bson.MaxKey:
		writeJSON(b, grid.D("$maxKey", int64(1)), nl, multi)
	default:
		writeString(b, fmt.Sprint(x))
	}
}

func writeString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r == '\b':
			b.WriteString(`\b`)
		case r == '\f':
			b.WriteString(`\f`)
		case r < ' ':
			fmt.Fprintf(b, `\u%04x`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
}
