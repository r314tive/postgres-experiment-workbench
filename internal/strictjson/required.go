package strictjson

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"
)

var jsonUnmarshalerType = reflect.TypeOf((*json.Unmarshaler)(nil)).Elem()

// LoadFileRequired reads one bounded file and applies ParseRequired to the
// exact byte snapshot returned by ReadFile.
func LoadFileRequired(path string, maxBytes int64, target any) error {
	content, err := ReadFile(path, maxBytes)
	if err != nil {
		return err
	}
	return ParseRequired(content, target)
}

// ParseRequired applies Parse and additionally requires every JSON property
// represented by a non-omitempty Go struct field. Presence is checked against
// the input bytes, so an omitted numeric, boolean, or string field cannot be
// confused with a field explicitly encoded with its zero value. Nested
// structs and every element of arrays, slices, and maps are checked
// recursively. Struct keys must match the declared spelling, even if a
// case-insensitive alias appears alongside the real key.
func ParseRequired(content []byte, target any) error {
	if err := Parse(content, target); err != nil {
		return err
	}

	decoder := json.NewDecoder(bytes.NewReader(content))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return err
	}
	var trailing any
	if err := decoder.Decode(&trailing); err != io.EOF {
		if err == nil {
			return fmt.Errorf("unexpected trailing JSON value")
		}
		return err
	}
	if err := validateRequiredFields(value, reflect.TypeOf(target), "$"); err != nil {
		return err
	}
	return nil
}

func validateRequiredFields(value any, targetType reflect.Type, path string) error {
	for targetType != nil && targetType.Kind() == reflect.Pointer {
		targetType = targetType.Elem()
	}
	if targetType == nil || implementsJSONUnmarshaler(targetType) {
		return nil
	}

	switch targetType.Kind() {
	case reflect.Struct:
		object, ok := value.(map[string]any)
		if !ok {
			return nil // Parse already reports JSON/Go type mismatches.
		}
		if err := checkObjectFields(object, targetType, path); err != nil {
			return err
		}
		// encoding/json accepts case-insensitive aliases. Every key in this
		// second decode must instead have matched one exact field name.
		if len(object) > 0 {
			keys := make([]string, 0, len(object))
			for key := range object {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			return fmt.Errorf("%s: unexpected property %q", path, keys[0])
		}
	case reflect.Array, reflect.Slice:
		array, ok := value.([]any)
		if !ok {
			return nil
		}
		if targetType.Kind() == reflect.Array && len(array) != targetType.Len() {
			return fmt.Errorf("%s: array has %d elements, want %d", path, len(array), targetType.Len())
		}
		for index, child := range array {
			if err := validateRequiredFields(child, targetType.Elem(), fmt.Sprintf("%s[%d]", path, index)); err != nil {
				return err
			}
		}
	case reflect.Map:
		object, ok := value.(map[string]any)
		if !ok || targetType.Key().Kind() != reflect.String {
			return nil
		}
		keys := make([]string, 0, len(object))
		for key := range object {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			child := object[key]
			if err := validateRequiredFields(child, targetType.Elem(), path+"."+key); err != nil {
				return err
			}
		}
	}
	return nil
}

// Embedded fields consume keys from the same object as their parent.
func checkObjectFields(object map[string]any, targetType reflect.Type, path string) error {
	for targetType.Kind() == reflect.Pointer {
		targetType = targetType.Elem()
	}
	for index := 0; index < targetType.NumField(); index++ {
		field := targetType.Field(index)
		if field.PkgPath != "" && !field.Anonymous {
			continue
		}
		name, omitEmpty, ignored, explicitName := requiredJSONField(field)
		if ignored {
			continue
		}
		if field.Anonymous && !explicitName && embeddedJSONStruct(field.Type) {
			if err := checkObjectFields(object, field.Type, path); err != nil {
				return err
			}
			continue
		}
		child, exists := object[name]
		if !exists {
			if omitEmpty {
				continue
			}
			return fmt.Errorf("%s.%s: required property is missing", path, name)
		}
		delete(object, name)
		if err := validateRequiredFields(child, field.Type, path+"."+name); err != nil {
			return err
		}
	}
	return nil
}

func embeddedJSONStruct(targetType reflect.Type) bool {
	for targetType.Kind() == reflect.Pointer {
		targetType = targetType.Elem()
	}
	return targetType.Kind() == reflect.Struct && !implementsJSONUnmarshaler(targetType)
}

func requiredJSONField(field reflect.StructField) (name string, omitEmpty, ignored, explicitName bool) {
	tag, tagged := field.Tag.Lookup("json")
	if tagged {
		parts := strings.Split(tag, ",")
		if parts[0] == "-" {
			return "", false, true, true
		}
		name = parts[0]
		explicitName = name != ""
		for _, option := range parts[1:] {
			if option == "omitempty" {
				omitEmpty = true
			}
		}
	}
	if name == "" {
		name = field.Name
	}
	return name, omitEmpty, false, explicitName
}

func implementsJSONUnmarshaler(targetType reflect.Type) bool {
	if targetType.Implements(jsonUnmarshalerType) {
		return true
	}
	return targetType.Kind() != reflect.Pointer && reflect.PointerTo(targetType).Implements(jsonUnmarshalerType)
}
