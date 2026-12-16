package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/mergekey"
)

const resolveWorkLimit = 100_000

var (
	validTool      = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	errResolveWork = errors.New("configuration complexity limit exceeded")
	getwd          = os.Getwd
	marshalYAML    = yaml.Dump
	mergeMappings  = func(input yaml.MergeKeyInput) (*yaml.Node, error) {
		return mergekey.New().MergeMappings(input)
	}
)

type workBudget struct {
	remaining int
}

func newWorkBudget() *workBudget {
	return &workBudget{remaining: resolveWorkLimit}
}

func (b *workBudget) spend() error {
	if b == nil || b.remaining <= 0 {
		return invalidFailure(errResolveWork)
	}
	b.remaining--
	return nil
}

func Resolve(opts Options) (Source, error) {
	cwd, err := workingDir(opts.CWD)
	if err != nil {
		return Source{}, &Error{Err: err}
	}
	if !validTool.MatchString(opts.Tool) {
		return Source{}, &Error{Err: ErrInvalidTool}
	}

	if opts.Path != "" {
		path := opts.Path
		if !filepath.IsAbs(path) {
			path = filepath.Join(cwd, path)
		}
		base := filepath.Base(path)
		return readSelected(path, opts.Tool, base == "outelier.yaml" || base == "out.yaml")
	}

	for _, name := range []string{opts.Tool + ".yaml", "outelier.yaml", "out.yaml"} {
		path := filepath.Join(cwd, name)
		source, err := readSelected(path, opts.Tool, name == "outelier.yaml" || name == "out.yaml")
		if err == nil {
			return source, nil
		}
		if errors.Is(err, ErrNotFound) {
			continue
		}
		return Source{}, err
	}
	return Source{}, &Error{Path: filepath.Join(cwd, opts.Tool+".yaml"), Err: ErrNotFound}
}

func workingDir(cwd string) (string, error) {
	if cwd == "" {
		return getwd()
	}
	return filepath.Abs(cwd)
}

func readSelected(path, tool string, unified bool) (Source, error) {
	contents, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Source{}, &Error{Path: path, Err: ErrNotFound}
		}
		return Source{}, &Error{Path: path, Err: err}
	}
	if !unified {
		section, err := dedicatedSection(contents)
		if err != nil {
			return Source{}, &Error{Path: path, Err: err}
		}
		return Source{Path: path, Section: section}, nil
	}
	section, err := unifiedSection(contents, tool)
	if err != nil {
		return Source{}, &Error{Path: path, Err: err}
	}
	return Source{Path: path, Section: section}, nil
}

func dedicatedSection(contents []byte) ([]byte, error) {
	return dedicatedSectionWithBudgets(contents, newWorkBudget(), newWorkBudget())
}

func dedicatedSectionWithBudgets(contents []byte, normalizeBudget, renameBudget *workBudget) ([]byte, error) {
	mapping, err := parseMappingDocument(contents)
	if err != nil {
		return nil, err
	}
	changed, err := normalizeMergeAliases(mapping, normalizeBudget)
	if err != nil {
		return nil, err
	}
	if !changed {
		return contents, nil
	}
	if err := renameAnchors(mapping, renameBudget); err != nil {
		return nil, err
	}
	section, err := marshalYAML(mapping)
	if err != nil {
		return nil, invalidFailure(err)
	}
	return section, nil
}

func normalizeMergeAliases(root *yaml.Node, budget *workBudget) (bool, error) {
	changed := false
	visited := make(map[*yaml.Node]bool)
	stack := []*yaml.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node == nil {
			continue
		}
		if err := budget.spend(); err != nil {
			return false, err
		}
		if visited[node] {
			continue
		}
		visited[node] = true
		if node.Kind == yaml.AliasNode {
			continue
		}
		if node.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(node.Content); i += 2 {
				if err := budget.spend(); err != nil {
					return false, err
				}
				key, err := resolveAlias(node.Content[i])
				if err != nil {
					return false, err
				}
				if !isMergeKey(key) {
					continue
				}
				if node.Content[i].Kind == yaml.AliasNode {
					replacement := *key
					replacement.Anchor = ""
					replacement.Alias = nil
					node.Content[i] = &replacement
					changed = true
				}
				value := node.Content[i+1]
				if value == nil || value.Kind != yaml.AliasNode {
					continue
				}
				resolved, err := resolveAlias(value)
				if err != nil {
					return false, err
				}
				if resolved.Kind != yaml.SequenceNode {
					continue
				}
				replacement, err := detachedNodeActive(resolved, budget)
				if err != nil {
					return false, err
				}
				node.Content[i+1] = replacement
				changed = true
				stack = append(stack, replacement)
			}
		}
		for i := len(node.Content) - 1; i >= 0; i-- {
			stack = append(stack, node.Content[i])
		}
	}
	return changed, nil
}

func unifiedSection(contents []byte, tool string) ([]byte, error) {
	mapping, err := parseMappingDocument(contents)
	if err != nil {
		return nil, err
	}
	effective, err := effectiveMapping(mapping)
	if err != nil {
		return nil, err
	}
	return selectUnifiedSection(effective, tool)
}

func selectUnifiedSection(effective *yaml.Node, tool string) ([]byte, error) {
	for i := 0; i+1 < len(effective.Content); i += 2 {
		key, err := resolveAlias(effective.Content[i])
		if err != nil {
			return nil, err
		}
		if key.Kind != yaml.ScalarNode || key.ShortTag() != "!!str" || key.Value != tool {
			continue
		}
		value, err := resolveAlias(effective.Content[i+1])
		if err != nil {
			return nil, err
		}
		if value.Kind != yaml.MappingNode || value.ShortTag() != "!!map" {
			return nil, invalidFailure(errors.New("tool configuration section must be a mapping"))
		}
		section, err := selfContainedSection(value)
		if err != nil {
			return nil, err
		}
		sectionBytes, err := marshalYAML(section)
		if err != nil {
			return nil, invalidFailure(err)
		}
		return sectionBytes, nil
	}
	return nil, ErrNotFound
}

func parseMappingDocument(contents []byte) (*yaml.Node, error) {
	var root yaml.Node
	if err := yaml.Load(contents, &root); err != nil {
		return nil, invalidFailure(err)
	}
	mapping := root.Content[0]
	if mapping.Kind != yaml.MappingNode || mapping.ShortTag() != "!!map" {
		return nil, invalidFailure(errors.New("configuration root must be a mapping"))
	}
	if err := rejectDuplicateKeys(mapping); err != nil {
		return nil, err
	}
	return mapping, nil
}

func resolveAlias(node *yaml.Node) (*yaml.Node, error) {
	if node == nil {
		return nil, invalidFailure(errors.New("configuration alias is missing"))
	}
	seen := make(map[*yaml.Node]bool)
	for node.Kind == yaml.AliasNode {
		if seen[node] {
			return nil, invalidFailure(errors.New("configuration alias is cyclic"))
		}
		seen[node] = true
		if node.Alias == nil {
			return nil, invalidFailure(errors.New("configuration alias is unresolved"))
		}
		node = node.Alias
	}
	return node, nil
}

func isMergeKey(node *yaml.Node) bool {
	if node == nil || node.Kind != yaml.ScalarNode {
		return false
	}
	if node.ShortTag() == "!!merge" {
		return true
	}
	return node.Tag == "" && node.Value == "<<" &&
		node.Style&(yaml.SingleQuotedStyle|yaml.DoubleQuotedStyle|yaml.LiteralStyle|yaml.FoldedStyle) == 0
}

func effectiveMapping(node *yaml.Node) (*yaml.Node, error) {
	return effectiveMappingActive(node, make(map[*yaml.Node]bool), newWorkBudget())
}

func effectiveMappingActive(node *yaml.Node, active map[*yaml.Node]bool, budget *workBudget) (*yaml.Node, error) {
	if err := budget.spend(); err != nil {
		return nil, err
	}
	resolved, err := resolveAlias(node)
	if err != nil {
		return nil, err
	}
	if resolved.Kind != yaml.MappingNode {
		return nil, invalidFailure(errors.New("configuration mapping is invalid"))
	}
	if active[resolved] {
		return nil, invalidFailure(errors.New("configuration merge is cyclic"))
	}
	active[resolved] = true
	defer delete(active, resolved)

	target := *resolved
	target.Content = nil
	var sources []*yaml.Node
	for i := 0; i+1 < len(resolved.Content); i += 2 {
		if err := budget.spend(); err != nil {
			return nil, err
		}
		key, err := resolveAlias(resolved.Content[i])
		if err != nil {
			return nil, err
		}
		if !isMergeKey(key) {
			target.Content = append(target.Content, resolved.Content[i], resolved.Content[i+1])
			continue
		}
		directive, err := resolveAlias(resolved.Content[i+1])
		if err != nil {
			return nil, err
		}
		candidates := []*yaml.Node{directive}
		if directive.Kind == yaml.SequenceNode {
			candidates = directive.Content
		}
		for _, candidate := range candidates {
			source, err := effectiveMappingActive(candidate, active, budget)
			if err != nil {
				return nil, err
			}
			sources = append(sources, source)
		}
	}
	if len(sources) == 0 {
		return &target, nil
	}
	merged, err := mergeMappings(yaml.MergeKeyInput{
		Target:  &target,
		Sources: sources,
		Key: func(key *yaml.Node) (any, error) {
			identity, err := keyIdentity(key, budget)
			if err != nil {
				return nil, err
			}
			return identity, nil
		},
	})
	if err != nil {
		return nil, invalidFailure(err)
	}
	return merged, nil
}

func selfContainedSection(root *yaml.Node) (*yaml.Node, error) {
	return selfContainedSectionWithBudgets(root, newWorkBudget(), newWorkBudget(), newWorkBudget())
}

func selfContainedSectionWithBudgets(root *yaml.Node, normalizeBudget, copyBudget, renameBudget *workBudget) (*yaml.Node, error) {
	if _, err := normalizeMergeAliases(root, normalizeBudget); err != nil {
		return nil, err
	}
	owned, err := boundedOwnedNodes(root, copyBudget)
	if err != nil {
		return nil, err
	}
	copier := &sectionCopier{
		owned:  owned,
		copies: make(map[*yaml.Node]*yaml.Node),
		active: make(map[*yaml.Node]bool),
		budget: copyBudget,
	}
	copied, err := copier.copy(root)
	if err != nil {
		return nil, err
	}
	if err := renameAnchors(copied, renameBudget); err != nil {
		return nil, err
	}
	return copied, nil
}

func boundedOwnedNodes(root *yaml.Node, budget *workBudget) (map[*yaml.Node]bool, error) {
	owned := make(map[*yaml.Node]bool)
	if root == nil {
		return owned, nil
	}
	stack := []*yaml.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node == nil || owned[node] || node.Kind == yaml.AliasNode {
			continue
		}
		if err := budget.spend(); err != nil {
			return nil, err
		}
		owned[node] = true
		for i := len(node.Content) - 1; i >= 0; i-- {
			stack = append(stack, node.Content[i])
		}
	}
	return owned, nil
}

type sectionCopier struct {
	owned  map[*yaml.Node]bool
	copies map[*yaml.Node]*yaml.Node
	active map[*yaml.Node]bool
	budget *workBudget
}

func (c *sectionCopier) copy(node *yaml.Node) (*yaml.Node, error) {
	if node == nil {
		return nil, invalidFailure(errors.New("configuration node is missing"))
	}
	if err := c.budget.spend(); err != nil {
		return nil, err
	}
	if node.Kind == yaml.AliasNode {
		target, err := resolveAlias(node)
		if err != nil {
			return nil, err
		}
		if !c.owned[target] {
			return detachedNodeActive(target, c.budget)
		}
		targetCopy, err := c.copy(target)
		if err != nil {
			return nil, err
		}
		alias := *node
		alias.Alias = targetCopy
		return &alias, nil
	}
	if c.active[node] {
		return nil, invalidFailure(errors.New("configuration structure is cyclic"))
	}
	if copied, ok := c.copies[node]; ok {
		return copied, nil
	}
	c.active[node] = true
	defer delete(c.active, node)

	clone := *node
	clone.Content = nil
	copied := &clone
	c.copies[node] = copied
	if len(node.Content) > 0 {
		clone.Content = make([]*yaml.Node, 0, len(node.Content))
		for _, child := range node.Content {
			childCopy, err := c.copy(child)
			if err != nil {
				return nil, err
			}
			clone.Content = append(clone.Content, childCopy)
		}
	}
	return copied, nil
}

func detachedNode(node *yaml.Node) (*yaml.Node, error) {
	return detachedNodeActive(node, newWorkBudget())
}

func detachedNodeActive(node *yaml.Node, budget *workBudget) (*yaml.Node, error) {
	owned, err := boundedOwnedNodes(node, budget)
	if err != nil {
		return nil, err
	}
	copier := &sectionCopier{
		owned:  owned,
		copies: make(map[*yaml.Node]*yaml.Node),
		active: make(map[*yaml.Node]bool),
		budget: budget,
	}
	return copier.copy(node)
}

func renameAnchors(root *yaml.Node, budget *workBudget) error {
	if root == nil {
		return invalidFailure(errors.New("configuration node is missing"))
	}
	type anchorEntry struct {
		node     *yaml.Node
		original string
	}
	var anchors []anchorEntry
	var aliases []*yaml.Node
	reserved := make(map[string]bool)
	visited := make(map[*yaml.Node]bool)
	stack := []*yaml.Node{root}
	for len(stack) > 0 {
		node := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if node == nil {
			continue
		}
		if err := budget.spend(); err != nil {
			return err
		}
		if visited[node] {
			continue
		}
		visited[node] = true
		if node.Kind == yaml.AliasNode {
			aliases = append(aliases, node)
			continue
		}
		if node.Anchor != "" {
			anchors = append(anchors, anchorEntry{node: node, original: node.Anchor})
			reserved[node.Anchor] = true
		}
		for i := len(node.Content) - 1; i >= 0; i-- {
			stack = append(stack, node.Content[i])
		}
	}
	assigned := make(map[*yaml.Node]string, len(anchors))
	used := make(map[string]bool, len(anchors))
	suffix := 1
	for _, entry := range anchors {
		name := entry.original
		if used[name] {
			for {
				suffix++
				candidate := name + "_" + strconv.Itoa(suffix)
				if !reserved[candidate] && !used[candidate] {
					name = candidate
					break
				}
			}
		}
		used[name] = true
		assigned[entry.node] = name
	}
	for node, name := range assigned {
		node.Anchor = name
	}
	for _, alias := range aliases {
		if name, ok := assigned[alias.Alias]; ok {
			alias.Value = name
		}
	}
	return nil
}

func rejectDuplicateKeys(node *yaml.Node) error {
	return rejectDuplicateKeysActive(node, newWorkBudget())
}

func rejectDuplicateKeysActive(node *yaml.Node, budget *workBudget) error {
	if node == nil {
		return nil
	}
	if err := budget.spend(); err != nil {
		return err
	}
	if node.Kind == yaml.MappingNode {
		keys := make(map[string]struct{}, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			if err := budget.spend(); err != nil {
				return err
			}
			identity, err := keyIdentity(node.Content[i], budget)
			if err != nil {
				return err
			}
			if _, ok := keys[identity]; ok {
				return duplicateFailure(errors.New("duplicate key"))
			}
			keys[identity] = struct{}{}
		}
	}
	for _, child := range node.Content {
		if err := rejectDuplicateKeysActive(child, budget); err != nil {
			return err
		}
	}
	return nil
}

func keyIdentity(node *yaml.Node, budget *workBudget) (string, error) {
	var identity strings.Builder
	if err := writeKeyIdentity(&identity, node, make(map[*yaml.Node]bool), budget); err != nil {
		return "", err
	}
	return identity.String(), nil
}

func writeKeyIdentity(b *strings.Builder, node *yaml.Node, active map[*yaml.Node]bool, budget *workBudget) error {
	if node == nil {
		b.WriteString("nil;")
		return nil
	}
	if err := budget.spend(); err != nil {
		return err
	}
	if node.Kind == yaml.AliasNode {
		target, err := resolveAlias(node)
		if err != nil {
			fmt.Fprintf(b, "alias:%p;", node)
			return nil
		}
		return writeKeyIdentity(b, target, active, budget)
	}
	if active[node] {
		fmt.Fprintf(b, "cycle:%p;", node)
		return nil
	}
	active[node] = true
	defer delete(active, node)

	b.WriteString(strconv.Itoa(int(node.Kind)))
	b.WriteByte(':')
	writeIdentityPart(b, node.ShortTag())
	switch node.Kind {
	case yaml.ScalarNode:
		writeIdentityPart(b, scalarIdentity(node))
	case yaml.SequenceNode:
		b.WriteString(strconv.Itoa(len(node.Content)))
		b.WriteByte('[')
		for _, child := range node.Content {
			if err := writeKeyIdentity(b, child, active, budget); err != nil {
				return err
			}
		}
		b.WriteByte(']')
	case yaml.MappingNode:
		pairs := make([]string, 0, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			var pair strings.Builder
			if err := writeKeyIdentity(&pair, node.Content[i], active, budget); err != nil {
				return err
			}
			if err := writeKeyIdentity(&pair, node.Content[i+1], active, budget); err != nil {
				return err
			}
			pairs = append(pairs, pair.String())
		}
		sort.Strings(pairs)
		b.WriteString(strconv.Itoa(len(pairs)))
		b.WriteByte('{')
		for _, pair := range pairs {
			writeIdentityPart(b, pair)
		}
		b.WriteByte('}')
	default:
		writeIdentityPart(b, node.Value)
	}
	return nil
}

func writeIdentityPart(b *strings.Builder, value string) {
	b.WriteString(strconv.Itoa(len(value)))
	b.WriteByte(':')
	b.WriteString(value)
}

func scalarIdentity(node *yaml.Node) string {
	if node.ShortTag() == "!!merge" {
		return "merge:" + node.Value
	}
	var value any
	if err := node.Decode(&value); err == nil {
		if value == nil {
			return "null"
		}
		if timestamp, ok := value.(time.Time); ok {
			return "time:" + timestamp.UTC().Format(time.RFC3339Nano)
		}
		return fmt.Sprintf("%T:%v", value, value)
	}
	return "raw:" + node.Value
}
