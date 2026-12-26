package gopcxmlda

import (
	"encoding/xml"
	"fmt"
	"reflect"
	"regexp"
	"unicode/utf8"
)

// checkXMLText returns an error if text can't be carried by XML as it is: it has to be valid
// UTF-8 and consist of characters of XML 1.0's production [2] Char. encoding/xml replaces
// anything else by U+FFFD without an error.
func checkXMLText(text string) error {
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			return fmt.Errorf("invalid UTF-8 at byte %d (0x%02x)", i, text[i])
		case r < 0x20 && r != '\t' && r != '\n' && r != '\r', r == 0xFFFE, r == 0xFFFF:
			return fmt.Errorf("%U at byte %d is not a character XML can carry", r, i)
		}
		i += size
	}
	return nil
}

// xmlName matches XML 1.0's production [5] Name.
var xmlName = regexp.MustCompile(`^[` + xmlNameStart + `][` + xmlNameStart + `\-.0-9\x{B7}\x{300}-\x{36F}\x{203F}-\x{2040}]*$`)

// xmlNameStart are the characters of XML 1.0's production [4] NameStartChar.
const xmlNameStart = `:A-Z_a-z\x{C0}-\x{D6}\x{D8}-\x{F6}\x{F8}-\x{2FF}\x{370}-\x{37D}\x{37F}-\x{1FFF}` +
	`\x{200C}-\x{200D}\x{2070}-\x{218F}\x{2C00}-\x{2FEF}\x{3001}-\x{D7FF}\x{F900}-\x{FDCF}` +
	`\x{FDF0}-\x{FFFD}\x{10000}-\x{EFFFF}`

// checkRequestText runs checkXMLText on every string in a request struct that is about to be
// marshalled, so that a field added later is covered too. path names v in the error. The
// name of an attribute in an xml.Attr, the key of an option, has to be an XML name, as
// encoding/xml writes it as it is. The Value of an xmlWriteValue is left to its MarshalXML,
// which only there is turned into text; any other kind that can't be checked is an error.
func checkRequestText(v reflect.Value, path string) error {
	switch v.Kind() {
	case reflect.String:
		if err := checkXMLText(v.String()); err != nil {
			return fmt.Errorf("gopcxmlda: %s: %w", path, err)
		}
	case reflect.Ptr:
		if !v.IsNil() {
			return checkRequestText(v.Elem(), path)
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if err := checkRequestText(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case reflect.Struct:
		if attr, ok := v.Interface().(xml.Attr); ok {
			// checkXMLText first: the pattern would take invalid UTF-8 for U+FFFD.
			if checkXMLText(attr.Name.Local) != nil || !xmlName.MatchString(attr.Name.Local) {
				return fmt.Errorf("gopcxmlda: option key %q is not a valid XML attribute name", attr.Name.Local)
			}
			return checkRequestText(reflect.ValueOf(attr.Value), fmt.Sprintf("option %q", attr.Name.Local))
		}
		for i := 0; i < v.NumField(); i++ {
			field := v.Type().Field(i)
			// encoding/xml ignores unexported fields.
			if field.PkgPath != "" || v.Type() == reflect.TypeOf(xmlWriteValue{}) && field.Name == "Value" {
				continue
			}
			name := field.Name
			if path != "" {
				name = path + "." + name
			}
			if err := checkRequestText(v.Field(i), name); err != nil {
				return err
			}
		}
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64:
	default:
		return fmt.Errorf("gopcxmlda: %s: can't check a %s for text XML can carry", path, v.Kind())
	}
	return nil
}
