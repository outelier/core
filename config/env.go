package config

import (
	"errors"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v4"
)

var (
	envKeyPattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

	errEnvMapping   = errors.New("environment must be a mapping")
	errEnvMalformed = errors.New("environment mapping is malformed")
	errEnvKeyName   = errors.New("environment key is not an ASCII name")

	errEnvKeyDuplicate    = errors.New("environment key is duplicated")
	errEnvValueString     = errors.New("environment value must be a string")
	errEnvValueNUL        = errors.New("environment value must not contain NUL")
	errEnvAliasCycle      = errors.New("environment alias is cyclic")
	errEnvAliasUnresolved = errors.New("environment alias is unresolved")
	errEnvMergeDepth      = errors.New("environment merge depth exceeds limit")
	errEnvMergeWork       = errors.New("environment merge work exceeds limit")
	errEnvMergeEntries    = errors.New("environment merge entries exceed limit")
)

// Bounds mirror the go-yaml v4 loader safeguards: its default nesting depth
// is 10000, while merge accumulation needs explicit work and entry budgets so
// shared aliases cannot amplify maps without limit.
const (
	maxEnvMergeDepth   = 10000
	maxEnvMergeWork    = 20000
	maxEnvMergeEntries = 5000
)

// Node is the exact YAML node type for raw configuration fields.
type Node = yaml.Node

// Env is a strict string-only runtime environment override mapping. The zero
// value resolves to an empty map. YAML nodes are converted explicitly with
// ParseEnv; diagnostics never include environment keys or values.
type Env struct {
	values map[string]string
}

// NewEnv returns an Env containing a copy of the given string overrides.
func NewEnv(values map[string]string) Env {
	copied := make(map[string]string, len(values))
	for key, value := range values {
		copied[key] = value
	}
	return Env{values: copied}
}

// ParseEnv parses a raw YAML env node. A nil or zero node means env was
// omitted and resolves to the zero Env. Decode env into a Node value, not a
// *Node field: YAML null and omission both decode to a nil pointer. Any present
// node must be a string-only mapping; aliases and merge keys are resolved from
// the raw node. Diagnostics never include environment keys or values.
func ParseEnv(node *Node) (Env, error) {
	if node == nil || node.IsZero() {
		return Env{}, nil
	}
	mapping, err := resolveEnvAlias(node)
	if err != nil {
		return Env{}, err
	}
	if mapping.Kind != yaml.MappingNode || mapping.ShortTag() != "!!map" {
		return Env{}, errEnvMapping
	}
	resolver := &envResolver{
		memo:   make(map[*yaml.Node]envResult),
		active: make(map[*yaml.Node]bool),
	}
	result, err := resolver.mapping(mapping)
	if err != nil {
		return Env{}, err
	}
	return Env{values: result}, nil
}

// Resolve validates the environment keys and values and returns a fresh map of string
// overrides. Resolving an omitted env returns an empty map.
func (e Env) Resolve() (map[string]string, error) {
	keys := make([]string, 0, len(e.values))
	for key := range e.values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	result := make(map[string]string, len(e.values))
	for _, key := range keys {
		if err := validateEnvKey(key); err != nil {
			return nil, err
		}
		if strings.ContainsRune(e.values[key], '\x00') {
			return nil, errEnvValueNUL
		}
		result[key] = e.values[key]
	}
	return result, nil
}

type envResult struct {
	values map[string]string
	err    error
}

type envResolver struct {
	memo    map[*yaml.Node]envResult
	active  map[*yaml.Node]bool
	depth   int
	work    int
	entries int
	workErr error
}

func (r *envResolver) addWork(n int) bool {
	if r.workErr != nil || r.work > maxEnvMergeWork-n {
		r.workErr = errEnvMergeWork
		return false
	}
	r.work += n
	return true
}

func (r *envResolver) addEntries(n int) error {
	if r.entries > maxEnvMergeEntries-n {
		return errEnvMergeEntries
	}
	r.entries += n
	return nil
}

func (r *envResolver) deref(node *yaml.Node) (*yaml.Node, error) {
	if node == nil {
		return nil, errEnvAliasUnresolved
	}
	seen := make(map[*yaml.Node]bool)
	for node.Kind == yaml.AliasNode {
		if seen[node] || r.active[node] {
			return nil, errEnvAliasCycle
		}
		seen[node] = true
		if node.Alias == nil {
			return nil, errEnvAliasUnresolved
		}
		node = node.Alias
	}
	if r.active[node] {
		return nil, errEnvAliasCycle
	}
	return node, nil
}

func (r *envResolver) mapping(node *yaml.Node) (map[string]string, error) {
	if cached, ok := r.memo[node]; ok {
		return cached.values, cached.err
	}
	if r.depth >= maxEnvMergeDepth {
		return nil, errEnvMergeDepth
	}
	r.depth++
	r.active[node] = true
	values, err := r.buildMapping(node)
	delete(r.active, node)
	r.depth--
	if err != nil {
		r.memo[node] = envResult{err: err}
		return nil, err
	}
	return r.memoValues(node, values)
}

func (r *envResolver) memoValues(node *yaml.Node, values map[string]string) (map[string]string, error) {
	if err := r.addEntries(len(values)); err != nil {
		r.memo[node] = envResult{err: err}
		return nil, err
	}
	r.memo[node] = envResult{values: values}
	return values, nil
}

func (r *envResolver) buildMapping(node *yaml.Node) (map[string]string, error) {
	if len(node.Content)%2 != 0 {
		return nil, errEnvMalformed
	}
	type entry struct {
		merge     bool
		key       string
		valueNode *yaml.Node
	}
	entries := make([]entry, 0, len(node.Content)/2)
	seen := make(map[string]struct{}, len(node.Content)/2)
	i := 0
	for ; i < len(node.Content) && r.addWork(1); i += 2 {
		key, err := r.deref(node.Content[i])
		if err != nil {
			return nil, err
		}
		valueNode := node.Content[i+1]
		if valueNode == nil {
			return nil, errEnvAliasUnresolved
		}
		if isEnvMergeKey(key) {
			if _, duplicate := seen["!!merge"]; duplicate {
				return nil, errEnvKeyDuplicate
			}
			seen["!!merge"] = struct{}{}
			entries = append(entries, entry{merge: true, valueNode: valueNode})
			continue
		}
		if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" {
			return nil, errEnvKeyName
		}
		if err := validateEnvKey(key.Value); err != nil {
			return nil, err
		}
		identity := "s:" + key.Value
		if _, duplicate := seen[identity]; duplicate {
			return nil, errEnvKeyDuplicate
		}
		seen[identity] = struct{}{}
		entries = append(entries, entry{key: key.Value, valueNode: valueNode})
	}
	explicit := make(map[string]string, len(entries))
	merged := map[string]string{}
	if r.workErr == nil {
		for j := 0; j < len(entries) && r.workErr == nil; j++ {
			item := entries[j]
			if item.merge {
				source, err := r.mergeValue(item.valueNode)
				if err != nil {
					return nil, err
				}
				if r.addWork(len(source)) {
					for name, value := range source {
						merged[name] = value
					}
				}
				continue
			}
			value, err := r.value(item.valueNode)
			if err != nil {
				return nil, err
			}
			explicit[item.key] = value
		}
	}
	result := make(map[string]string, len(merged)+len(explicit))
	if r.addWork(len(merged) + len(explicit)) {
		for name, value := range merged {
			result[name] = value
		}
		for name, value := range explicit {
			result[name] = value
		}
	}
	if r.workErr != nil {
		return nil, r.workErr
	}
	return result, nil
}

func (r *envResolver) value(node *yaml.Node) (string, error) {
	resolved, err := r.deref(node)
	if err != nil {
		return "", err
	}
	if resolved.Kind != yaml.ScalarNode || resolved.ShortTag() != "!!str" {
		return "", errEnvValueString
	}
	return resolved.Value, nil
}

func (r *envResolver) mergeValue(node *yaml.Node) (map[string]string, error) {
	resolved, err := r.deref(node)
	if err != nil {
		return nil, err
	}
	if resolved.Kind == yaml.MappingNode && resolved.ShortTag() == "!!map" {
		return r.mapping(resolved)
	}
	if resolved.Kind != yaml.SequenceNode || resolved.ShortTag() != "!!seq" {
		return nil, errEnvMapping
	}
	if cached, ok := r.memo[resolved]; ok {
		return cached.values, cached.err
	}
	r.active[resolved] = true
	combined, mergeErr := r.mergeSequence(resolved)
	delete(r.active, resolved)
	if mergeErr != nil {
		r.memo[resolved] = envResult{err: mergeErr}
		return nil, mergeErr
	}
	return r.memoValues(resolved, combined)
}

func (r *envResolver) mergeSequence(node *yaml.Node) (map[string]string, error) {
	combined := make(map[string]string)
	for i := 0; i < len(node.Content) && r.workErr == nil && r.addWork(1); i++ {
		childNode, err := r.deref(node.Content[i])
		if err != nil {
			return nil, err
		}
		if childNode.Kind != yaml.MappingNode || childNode.ShortTag() != "!!map" {
			return nil, errEnvMapping
		}
		values, err := r.mapping(childNode)
		if err != nil {
			return nil, err
		}
		if r.addWork(len(values)) {
			for name, value := range values {
				if _, exists := combined[name]; !exists {
					combined[name] = value
				}
			}
		}
	}
	if r.workErr != nil {
		return nil, r.workErr
	}
	return combined, nil
}

func isEnvMergeKey(node *yaml.Node) bool {
	if node.Kind != yaml.ScalarNode {
		return false
	}
	if node.ShortTag() == "!!merge" {
		return true
	}
	return node.Tag == "" && node.Value == "<<" &&
		node.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0
}

func resolveEnvAlias(node *yaml.Node) (*yaml.Node, error) {
	seen := map[*yaml.Node]bool{}
	for node != nil && node.Kind == yaml.AliasNode {
		if seen[node] {
			return nil, errEnvAliasCycle
		}
		seen[node] = true
		node = node.Alias
	}
	if node == nil {
		return nil, errEnvAliasUnresolved
	}
	return node, nil
}

func validateEnvKey(key string) error {
	if !envKeyPattern.MatchString(key) {
		return errEnvKeyName
	}
	return nil
}
