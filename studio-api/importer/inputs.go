package importer

import "strings"

// inputSet holds the input paths of one table. Each path has one type, and a
// path is either a value or the parent of other paths, never both. The set
// is the input schema of the draft.
type inputSet struct {
	leaves  map[string]valueType
	parents map[string]bool
}

func newInputSet() *inputSet {
	return &inputSet{leaves: map[string]valueType{}, parents: map[string]bool{}}
}

// add records the path with its type. It returns false when the path clashes
// with a path already in the set (a value that is also a parent, or the same
// path with another type).
func (s *inputSet) add(path []string, vt valueType) bool {
	key := strings.Join(path, ".")
	if s.parents[key] {
		return false
	}
	if old, ok := s.leaves[key]; ok && old != vt {
		return false
	}
	for i := 1; i < len(path); i++ {
		prefix := strings.Join(path[:i], ".")
		if _, ok := s.leaves[prefix]; ok {
			return false
		}
		s.parents[prefix] = true
	}
	s.leaves[key] = vt
	return true
}

// schema is the input schema of the draft: an object whose properties are the
// paths, nested as their dots say. No input is required: a missing input is
// null, and only "-" matches it.
func (s *inputSet) schema() map[string]any {
	return s.object("")
}

func (s *inputSet) object(prefix string) map[string]any {
	props := map[string]any{}
	for key, vt := range s.leaves {
		if parentOf(key) == prefix {
			props[lastOf(key)] = vt.schema()
		}
	}
	for key := range s.parents {
		if parentOf(key) == prefix {
			props[lastOf(key)] = s.object(key)
		}
	}
	return map[string]any{"type": "object", "properties": props}
}

func parentOf(key string) string {
	if i := strings.LastIndex(key, "."); i >= 0 {
		return key[:i]
	}
	return ""
}

func lastOf(key string) string {
	return key[strings.LastIndex(key, ".")+1:]
}
