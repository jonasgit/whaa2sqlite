package main

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// dateLayout is how Jet DATETIME values are stored in SQLite. It is the
// format SQLite's own date functions read and write.
const dateLayout = "2006-01-02 15:04:05"

// cp1252High maps bytes 0x80-0x9F of Windows code page 1252 to Unicode.
// Bytes 0xA0-0xFF are the same as Latin-1. Jet 1.x/2.x stores text in the
// Windows ANSI code page, which is 1252 on Swedish systems.
var cp1252High = [32]rune{
	'€', 0x81, '‚', 'ƒ', '„', '…', '†', '‡', 'ˆ', '‰', 'Š', '‹', 'Œ', 0x8D, 'Ž', 0x8F,
	0x90, '‘', '’', '“', '”', '•', '–', '—', '˜', '™', 'š', '›', 'œ', 0x9D, 'ž', 'Ÿ',
}

// ansiToString decodes text the ODBC driver returned as 8-bit characters.
func ansiToString(b []byte) string {
	var sb strings.Builder
	for _, c := range b {
		switch {
		case c < 0x80:
			sb.WriteByte(c)
		case c < 0xA0:
			sb.WriteRune(cp1252High[c-0x80])
		default:
			sb.WriteRune(rune(c))
		}
	}
	return sb.String()
}

// mdbToSQLite converts a value read from the MDB through ODBC into the
// value stored in SQLite for a column of the given Jet type.
func mdbToSQLite(c *Column, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch c.Type {
	case jetBit:
		b, err := toBool(v)
		if err != nil {
			return nil, err
		}
		if b {
			return int64(1), nil
		}
		return int64(0), nil
	case jetCounter, jetByte, jetShort, jetLong:
		return toInt(v)
	case jetCurrency:
		f, err := toFloat(v)
		return roundCurrency(f), err
	case jetDouble:
		return toFloat(v)
	case jetDateTime:
		t, err := toTime(v)
		if err != nil {
			return nil, err
		}
		return t.Format(dateLayout), nil
	case jetText, jetMemo:
		if b, ok := v.([]byte); ok {
			// The driver returned 8-bit characters in the ANSI code page.
			return ansiToString(b), nil
		}
		return toText(v), nil
	}
	return nil, fmt.Errorf("cannot convert %T to %s", v, c.Type)
}

// sqliteToMDB converts a value read from SQLite into the value bound as a
// parameter when inserting into a Jet column of the given type.
func sqliteToMDB(c *Column, v any) (any, error) {
	if v == nil {
		return nil, nil
	}
	switch c.Type {
	case jetBit:
		return toBool(v)
	case jetCounter, jetByte, jetShort, jetLong:
		n, err := toInt(v)
		if err != nil {
			return nil, err
		}
		lo, hi := int64(math.MinInt32), int64(math.MaxInt32)
		switch c.Type {
		case jetByte:
			lo, hi = 0, 255
		case jetShort:
			lo, hi = math.MinInt16, math.MaxInt16
		}
		if n < lo || n > hi {
			return nil, fmt.Errorf("%d is out of range for %s", n, c.Type)
		}
		return n, nil
	case jetCurrency:
		f, err := toFloat(v)
		return roundCurrency(f), err
	case jetDouble:
		return toFloat(v)
	case jetDateTime:
		return toTime(v)
	case jetText, jetMemo:
		s := toText(v)
		if c.Type == jetText && utf8.RuneCountInString(s) > c.Size {
			return nil, fmt.Errorf("text is %d characters, longer than TEXT(%d)", utf8.RuneCountInString(s), c.Size)
		}
		return s, nil
	}
	return nil, fmt.Errorf("cannot convert %T to %s", v, c.Type)
}

func roundCurrency(f float64) float64 { return math.Round(f*10000) / 10000 }

func toBool(v any) (bool, error) {
	if b, ok := v.(bool); ok {
		return b, nil
	}
	n, err := toInt(v)
	return n != 0, err
}

func toInt(v any) (int64, error) {
	switch x := v.(type) {
	case int64:
		return x, nil
	case int32:
		return int64(x), nil
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	case float64:
		if x != math.Trunc(x) {
			return 0, fmt.Errorf("%v is not a whole number", x)
		}
		return int64(x), nil
	case []byte:
		return toInt(string(x))
	case string:
		n, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not a whole number", x)
		}
		return n, nil
	}
	return 0, fmt.Errorf("cannot convert %T to an integer", v)
}

func toFloat(v any) (float64, error) {
	switch x := v.(type) {
	case float64:
		return x, nil
	case int64:
		return float64(x), nil
	case int32:
		return float64(x), nil
	case []byte:
		return toFloat(string(x))
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err != nil {
			return 0, fmt.Errorf("%q is not a number", x)
		}
		return f, nil
	}
	return 0, fmt.Errorf("cannot convert %T to a number", v)
}

// toTime returns the wall-clock date and time in v, in whole seconds (Jet
// stores no fractions). Text is "YYYY-MM-DD HH:MM:SS" or "YYYY-MM-DD".
func toTime(v any) (time.Time, error) {
	var t time.Time
	switch x := v.(type) {
	case time.Time:
		t = x.Round(time.Second)
	case []byte:
		return toTime(string(x))
	case string:
		var err error
		s := strings.TrimSpace(x)
		if t, err = time.Parse(dateLayout, s); err != nil {
			if t, err = time.Parse("2006-01-02", s); err != nil {
				return time.Time{}, fmt.Errorf("%q is not a date", x)
			}
		}
	default:
		return time.Time{}, fmt.Errorf("cannot convert %T to a date", v)
	}
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.Local), nil
}

func toText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	}
	return fmt.Sprint(v)
}
