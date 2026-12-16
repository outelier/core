package config

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v4"
)

type envDecodeConfig struct {
	Env Node `yaml:"env"`
}

type envAliasConfig struct {
	Shared Node `yaml:"shared"`
	Env    Node `yaml:"env"`
}

type envTask struct {
	Name string `yaml:"name"`
	Env  Node   `yaml:"env"`
}

type envTaskDocument struct {
	Record  envTask   `yaml:"record"`
	Records []envTask `yaml:"records"`
	Default Node      `yaml:",omitempty"`
	Tagged  Node      `yaml:"tagged,omitempty"`
	Plain   Node
}

func resolveEnvNode(node *Node) (map[string]string, error) {
	env, err := ParseEnv(node)
	if err != nil {
		return nil, err
	}
	return env.Resolve()
}

func TestEnvOmittedProgrammaticAndResolve(t *testing.T) {
	var omitted Env
	got, err := omitted.Resolve()
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("omitted Resolve() = %v, %v", got, err)
	}

	empty := NewEnv(nil)
	if got, err := empty.Resolve(); err != nil || len(got) != 0 {
		t.Fatalf("empty Resolve() = %v, %v", got, err)
	}

	source := map[string]string{"FOO": "bar"}
	env := NewEnv(source)
	source["FOO"] = "changed"
	got, err = env.Resolve()
	if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar"}) {
		t.Fatalf("Resolve() = %v, %v", got, err)
	}
	got["FOO"] = "mutated"
	again, err := env.Resolve()
	if err != nil || !reflect.DeepEqual(again, map[string]string{"FOO": "bar"}) {
		t.Fatalf("second Resolve() = %v, %v", again, err)
	}

	const secret = "s3cr3t-programmatic"
	for _, key := range []string{"bad-key"} {
		_, err := NewEnv(map[string]string{key: secret}).Resolve()
		if err == nil || strings.Contains(err.Error(), key) || strings.Contains(err.Error(), secret) {
			t.Fatalf("invalid key %q error = %v", key, err)
		}
	}

	node := Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Tag: "!!int", Value: "123"},
		{Kind: yaml.ScalarNode, Tag: "!!str", Value: secret},
	}}
	if _, err := ParseEnv(&node); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("ParseEnv() error = %v", err)
	}
}

func TestEnvRejectsNULValues(t *testing.T) {
	const secret = "private-value"
	if _, err := NewEnv(map[string]string{"VALUE": secret + "\x00"}).Resolve(); err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("programmatic NUL value error = %v", err)
	}
	_, err := Decode[envDecodeConfig]([]byte("env: {VALUE: \"private-value\\0\"}\n"), func(value envDecodeConfig) error {
		_, err := resolveEnvNode(&value.Env)
		return err
	})
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("decoded NUL value error = %v", err)
	}
}

func TestEnvAllowsProductSpecificKeys(t *testing.T) {
	want := map[string]string{"GIT_INDEX_FILE": "custom-index", "gIt_home": "custom-home"}
	got, err := NewEnv(want).Resolve()
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("programmatic environment = %v, %v", got, err)
	}
	_, err = Decode[envDecodeConfig]([]byte("env: {GIT_INDEX_FILE: custom-index, gIt_home: custom-home}\n"), func(value envDecodeConfig) error {
		got, err := resolveEnvNode(&value.Env)
		if err == nil && !reflect.DeepEqual(got, want) {
			t.Fatalf("decoded environment = %v, want %v", got, want)
		}
		return err
	})
	if err != nil {
		t.Fatalf("decode environment: %v", err)
	}
}

func TestValidateEnvKey(t *testing.T) {
	for _, key := range []string{"FOO", "_A", "a1", "OUTFLOW_SKIP_HOOKS"} {
		if err := validateEnvKey(key); err != nil {
			t.Fatalf("validateEnvKey(%q) = %v", key, err)
		}
	}
	for _, key := range []string{"", "1START", "bad-key", "café"} {
		if err := validateEnvKey(key); err == nil {
			t.Fatalf("validateEnvKey(%q) accepted", key)
		}
	}
}

func TestDecodeStrictEnv(t *testing.T) {
	t.Run("omitted", func(t *testing.T) {
		if _, err := Decode[envDecodeConfig]([]byte("{}\n"), func(value envDecodeConfig) error {
			got, err := resolveEnvNode(&value.Env)
			if err != nil || len(got) != 0 {
				t.Fatalf("omitted env = %v, %v", got, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("mapping", func(t *testing.T) {
		if _, err := Decode[envDecodeConfig]([]byte("env:\n  FOO: bar\n  EMPTY: \"\"\n  QUOTED: 'quoted value'\n  TAGGED: !!str tagged\n"), func(value envDecodeConfig) error {
			got, err := resolveEnvNode(&value.Env)
			if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar", "EMPTY": "", "QUOTED": "quoted value", "TAGGED": "tagged"}) {
				t.Fatalf("mapping env = %v, %v", got, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("explicit map tag", func(t *testing.T) {
		if _, err := Decode[envDecodeConfig]([]byte("env: !!map {FOO: bar}\n"), func(value envDecodeConfig) error {
			got, err := resolveEnvNode(&value.Env)
			if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar"}) {
				t.Fatalf("tagged mapping env = %v, %v", got, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("empty mapping", func(t *testing.T) {
		if _, err := Decode[envDecodeConfig]([]byte("env: {}\n"), func(value envDecodeConfig) error {
			got, err := resolveEnvNode(&value.Env)
			if err != nil || len(got) != 0 {
				t.Fatalf("empty mapping env = %v, %v", got, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("aliases", func(t *testing.T) {
		source := "shared: &shared\n  FOO: bar\nenv: *shared\n"
		if _, err := Decode[envAliasConfig]([]byte(source), func(value envAliasConfig) error {
			if value.Env.Kind != yaml.AliasNode || value.Env.Alias == nil {
				t.Fatalf("raw env node = %#v, want alias node", value.Env)
			}
			for _, env := range []Node{value.Shared, value.Env} {
				got, err := resolveEnvNode(&env)
				if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar"}) {
					t.Fatalf("aliased env = %v, %v", got, err)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("raw node distinctions", func(t *testing.T) {
		if _, err := Decode[envDecodeConfig]([]byte("{}\n"), func(value envDecodeConfig) error {
			if !value.Env.IsZero() {
				t.Fatalf("omitted env node = %#v, want zero", value.Env)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := Decode[envDecodeConfig]([]byte("env: null\n"), func(value envDecodeConfig) error {
			if value.Env.Kind != yaml.ScalarNode || value.Env.ShortTag() != "!!null" {
				t.Fatalf("null env node = %#v", value.Env)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		source := "shared: &shared\n  FOO: bar\nenv:\n  <<: *shared\n  BAZ: qux\n"
		if _, err := Decode[envAliasConfig]([]byte(source), func(value envAliasConfig) error {
			if value.Env.Kind != yaml.MappingNode {
				t.Fatalf("merged env node kind = %v", value.Env.Kind)
			}
			foundMerge := false
			for i := 0; i+1 < len(value.Env.Content); i += 2 {
				if isEnvMergeKey(value.Env.Content[i]) {
					foundMerge = true
				}
			}
			if !foundMerge {
				t.Fatalf("merged env node lost raw merge key: %#v", value.Env.Content)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	const secret = "s3cr3t-decoded"
	rejected := []string{
		"env: null\n",
		"env:\n",
		"env: ~\n",
		"env: value\n",
		"env: !!str value\n",
		"env: [a, b]\n",
		"env: !custom {FOO: " + secret + "}\n",
		"env: {FOO: 123}\n",
		"env: {FOO: " + secret + ", BAR: true}\n",

		"env: {bad-key: " + secret + "}\n",
		"env: {FOO: " + secret + ", BAR: null}\n",
	}
	for _, source := range rejected {
		t.Run("rejected/"+strings.ReplaceAll(strings.TrimSpace(source), "\n", " "), func(t *testing.T) {
			_, err := Decode[envDecodeConfig]([]byte(source), func(value envDecodeConfig) error {
				_, err := resolveEnvNode(&value.Env)
				return err
			})
			if err == nil {
				t.Fatal("invalid env accepted")
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked secret: %v", err)
			}
			if strings.Contains(source, "null") || source == "env:\n" || source == "env: ~\n" {
				if !strings.Contains(err.Error(), "validation failed") {
					t.Fatalf("null env error = %v, want validation failed", err)
				}
			}
		})
	}
}

func TestDecodePreservesNestedNullEnvNodes(t *testing.T) {
	source := "record:\n  env: null\n" +
		"records:\n" +
		"  - env: null\n" +
		"  - name: anchored\n    env: &a null\n" +
		"  - env: *a\n" +
		"default: null\n" +
		"tagged: null\n" +
		"plain: null\n"
	if _, err := Decode[envTaskDocument]([]byte(source), func(value envTaskDocument) error {
		envs := []Node{
			value.Record.Env,
			value.Records[0].Env,
			value.Records[1].Env,
			value.Records[2].Env,
			value.Default,
			value.Tagged,
			value.Plain,
		}
		for i, env := range envs {
			if _, err := ParseEnv(&env); err == nil {
				t.Errorf("env %d accepted null", i)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestParseEnvProgrammaticNodes(t *testing.T) {
	const secret = "s3cr3t-direct"
	stringNode := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	mappingNode := func(tag string, content ...*yaml.Node) yaml.Node {
		return yaml.Node{Kind: yaml.MappingNode, Tag: tag, Content: content}
	}
	assertRejected := func(t *testing.T, node *yaml.Node, want string, secrets ...string) {
		t.Helper()
		_, err := resolveEnvNode(node)
		if err == nil {
			t.Fatal("node was accepted")
		}
		if want != "" && !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %q", err, want)
		}
		for _, value := range secrets {
			if value != "" && strings.Contains(err.Error(), value) {
				t.Fatalf("error leaked %q: %v", value, err)
			}
		}
	}

	t.Run("valid", func(t *testing.T) {
		if got, err := resolveEnvNode(nil); err != nil || !reflect.DeepEqual(got, map[string]string{}) {
			t.Fatalf("nil node = %v, %v", got, err)
		}
		if _, err := resolveEnvAlias(nil); err == nil {
			t.Fatal("resolveEnvAlias(nil) accepted")
		}
		zero := yaml.Node{}
		if got, err := resolveEnvNode(&zero); err != nil || !reflect.DeepEqual(got, map[string]string{}) {
			t.Fatalf("zero node = %v, %v", got, err)
		}
		empty := mappingNode("!!map")
		if got, err := resolveEnvNode(&empty); err != nil || !reflect.DeepEqual(got, map[string]string{}) {
			t.Fatalf("empty mapping = %v, %v", got, err)
		}
		defaultTag := mappingNode("", stringNode("FOO"), stringNode("bar"))
		if got, err := resolveEnvNode(&defaultTag); err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar"}) {
			t.Fatalf("default-tag mapping = %v, %v", got, err)
		}

		value := stringNode("plain")
		valueAlias := &yaml.Node{Kind: yaml.AliasNode, Alias: value}
		keyValue := stringNode("ALIAS_KEY")
		keyAlias := &yaml.Node{Kind: yaml.AliasNode, Alias: keyValue}
		aliased := mappingNode("!!map", keyAlias, valueAlias)
		if got, err := resolveEnvNode(&aliased); err != nil || !reflect.DeepEqual(got, map[string]string{"ALIAS_KEY": "plain"}) {
			t.Fatalf("key/value aliases = %v, %v", got, err)
		}

		target := mappingNode("!!map", stringNode("FOO"), stringNode("bar"))
		rootAlias := yaml.Node{Kind: yaml.AliasNode, Alias: &target}
		if got, err := resolveEnvNode(&rootAlias); err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar"}) {
			t.Fatalf("root alias = %v, %v", got, err)
		}
	})

	cyclic := func() *yaml.Node {
		node := &yaml.Node{Kind: yaml.AliasNode}
		node.Alias = node
		return node
	}
	invalid := []struct {
		name   string
		node   yaml.Node
		want   string
		secret string
	}{
		{
			name: "odd mapping content",
			node: mappingNode("!!map", stringNode("FOO")),
			want: "malformed",
		},
		{
			name:   "non-map tag",
			node:   mappingNode("!custom", stringNode("FOO"), stringNode(secret)),
			want:   "mapping",
			secret: secret,
		},
		{
			name:   "non-mapping root",
			node:   yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: secret},
			want:   "mapping",
			secret: secret,
		},
		{
			name: "cyclic root alias",
			node: *cyclic(),
			want: "cyclic",
		},
		{
			name: "unresolved root alias",
			node: yaml.Node{Kind: yaml.AliasNode},
			want: "unresolved",
		},
		{
			name: "cyclic key alias",
			node: mappingNode("!!map", cyclic(), stringNode("value")),
			want: "cyclic",
		},
		{
			name: "unresolved key alias",
			node: mappingNode("!!map", &yaml.Node{Kind: yaml.AliasNode}, stringNode("value")),
			want: "unresolved",
		},
		{
			name: "nil key node",
			node: mappingNode("!!map", nil, stringNode("value")),
			want: "unresolved",
		},
		{
			name:   "non-string scalar key tag",
			node:   mappingNode("!!map", &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: "123"}, stringNode(secret)),
			want:   "key",
			secret: secret,
		},
		{
			name:   "non-scalar key",
			node:   mappingNode("!!map", &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}, stringNode(secret)),
			want:   "key",
			secret: secret,
		},
		{
			name: "cyclic value alias",
			node: mappingNode("!!map", stringNode("FOO"), cyclic()),
			want: "cyclic",
		},
		{
			name: "unresolved value alias",
			node: mappingNode("!!map", stringNode("FOO"), &yaml.Node{Kind: yaml.AliasNode}),
			want: "unresolved",
		},
		{
			name: "nil value node",
			node: mappingNode("!!map", stringNode("FOO"), nil),
			want: "unresolved",
		},
		{
			name:   "non-string scalar value tag",
			node:   mappingNode("!!map", stringNode("FOO"), &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: secret}),
			want:   "value",
			secret: secret,
		},
		{
			name:   "non-scalar value",
			node:   mappingNode("!!map", stringNode("FOO"), &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{stringNode(secret)}}),
			want:   "value",
			secret: secret,
		},
		{
			name:   "duplicate keys",
			node:   mappingNode("!!map", stringNode("FOO"), stringNode(secret+"-a"), stringNode("FOO"), stringNode(secret+"-b")),
			want:   "duplicated",
			secret: secret,
		},
	}
	for _, tc := range invalid {
		t.Run("rejected/"+tc.name, func(t *testing.T) {
			node := tc.node
			assertRejected(t, &node, tc.want, tc.secret)
		})
	}
}

type envNestedHolder struct {
	Env Node `yaml:"env"`
}

type envPointerConfig struct {
	Nested *envNestedHolder `yaml:"nested"`
}

type envMapConfig struct {
	Entries map[string]envNestedHolder `yaml:"entries"`
	Values  map[string]Node            `yaml:"values"`
}

type envArrayConfig struct {
	Items [2]envNestedHolder `yaml:"items"`
}

type envInlineHolder struct {
	Env Node `yaml:"env"`
}

type EnvPlainEmbed string

type EnvAnonHolder struct {
	Env Node `yaml:"env"`
}

type envAnonConfig struct {
	EnvAnonHolder
}

type envInlineConfig struct {
	Inner    envInlineHolder `yaml:",inline"`
	Ignored  Node            `yaml:"-"`
	Plain    Node
	Other    string `yaml:"other"`
	Optional string `yaml:"optional,omitempty"`
	EnvPlainEmbed
	hidden Node
}

type envInlineMapConfig struct {
	Env   Node            `yaml:"env"`
	Extra map[string]Node `yaml:",inline"`
}

type envOnlyIgnoredConfig struct {
	Ignored Node `yaml:"-"`
	hidden  Node
	Name    string `yaml:"name"`
}

type envPointerSliceConfig struct {
	Envs []Node `yaml:"envs"`
}

type envPointerArrayConfig struct {
	Items [1]envNestedHolder `yaml:"items"`
}

type envPointerMapConfig struct {
	Values map[string]Node `yaml:"values"`
}

type acceptsYAML struct {
	Env Node `yaml:"env"`
}

func (*acceptsYAML) UnmarshalYAML(*yaml.Node) error { return nil }

type envMergeNullConfig struct {
	Anchor envNestedHolder `yaml:"anchor"`
	Env    Node            `yaml:"env"`
}

type envMergeConfig struct {
	First  Node `yaml:"first"`
	Second Node `yaml:"second"`
	Env    Node `yaml:"env"`
}

type envSliceConfig struct {
	Envs []Node `yaml:"envs"`
}

func TestDecodeRejectsNullEnvInPointersMapsArraysInlineAndMerge(t *testing.T) {
	const want = "validation failed"
	t.Run("pointer struct", func(t *testing.T) {
		_, err := Decode[envPointerConfig]([]byte("nested:\n  env: null\n"), func(value envPointerConfig) error {
			if value.Nested == nil {
				t.Fatal("nested pointer is nil")
			}
			_, err := resolveEnvNode(&value.Nested.Env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("map struct values", func(t *testing.T) {
		_, err := Decode[envMapConfig]([]byte("entries:\n  one:\n    env: null\n"), func(value envMapConfig) error {
			entry := value.Entries["one"]
			_, err := resolveEnvNode(&entry.Env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("map node values", func(t *testing.T) {
		_, err := Decode[envMapConfig]([]byte("values:\n  FOO: null\n"), func(value envMapConfig) error {
			env := value.Values["FOO"]
			_, err := resolveEnvNode(&env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("array", func(t *testing.T) {
		source := "items:\n  - env: null\n  - env:\n      FOO: ok\n"
		_, err := Decode[envArrayConfig]([]byte(source), func(value envArrayConfig) error {
			_, err := resolveEnvNode(&value.Items[0].Env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("inline", func(t *testing.T) {
		_, err := Decode[envInlineConfig]([]byte("env: null\nother: x\n"), func(value envInlineConfig) error {
			_, err := resolveEnvNode(&value.Inner.Env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	t.Run("merge", func(t *testing.T) {
		source := "anchor: &base\n  env: null\n<<: *base\n"
		_, err := Decode[envMergeNullConfig]([]byte(source), func(value envMergeNullConfig) error {
			_, err := resolveEnvNode(&value.Env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("error = %v, want %q", err, want)
		}
	})

	for _, source := range []string{
		"envs:\n  - FOO: bar\n  - null\n",
		"envs:\n  - null\n  - FOO: bar\n",
	} {
		t.Run("slice/"+strings.ReplaceAll(source, "\n", " "), func(t *testing.T) {
			_, err := Decode[envSliceConfig]([]byte(source), func(value envSliceConfig) error {
				for _, env := range value.Envs {
					if _, err := resolveEnvNode(&env); err != nil {
						return err
					}
				}
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("error = %v, want %q", err, want)
			}
		})
	}
}

func TestDecodeRejectsExplicitNullTaggedEnvMapping(t *testing.T) {
	const secret = "s3cr3t-null-tag"
	for _, tag := range []string{"!!null", "!<tag:yaml.org,2002:null>"} {
		t.Run(tag+"/empty", func(t *testing.T) {
			source := "env: " + tag + " {}\n"
			_, err := Decode[envDecodeConfig]([]byte(source), func(value envDecodeConfig) error {
				_, err := resolveEnvNode(&value.Env)
				return err
			})
			if err == nil || !strings.Contains(err.Error(), "validation failed") {
				t.Fatalf("error = %v, want validation failed", err)
			}
		})
		t.Run(tag+"/content", func(t *testing.T) {
			source := "env: " + tag + " {FOO: " + secret + "}\n"
			_, err := Decode[envDecodeConfig]([]byte(source), func(value envDecodeConfig) error {
				_, err := resolveEnvNode(&value.Env)
				return err
			})
			if err == nil {
				t.Fatal("null-tagged env mapping accepted")
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked secret: %v", err)
			}
		})
	}
}

func TestDecodeAcceptsEnvMappingMerge(t *testing.T) {
	t.Run("single merge", func(t *testing.T) {
		source := "first: &base\n  FOO: bar\nenv:\n  <<: *base\n  BAZ: qux\n"
		if _, err := Decode[envMergeConfig]([]byte(source), func(value envMergeConfig) error {
			got, err := resolveEnvNode(&value.Env)
			if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar", "BAZ": "qux"}) {
				t.Fatalf("merged env = %v, %v", got, err)
			}
			first, err := resolveEnvNode(&value.First)
			if err != nil || !reflect.DeepEqual(first, map[string]string{"FOO": "bar"}) {
				t.Fatalf("source env = %v, %v", first, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("explicit overrides merge", func(t *testing.T) {
		source := "first: &base\n  FOO: base\n  KEEP: yes-value\nenv:\n  <<: *base\n  FOO: override\n"
		if _, err := Decode[envMergeConfig]([]byte(source), func(value envMergeConfig) error {
			got, err := resolveEnvNode(&value.Env)
			if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "override", "KEEP": "yes-value"}) {
				t.Fatalf("merged env = %v, %v", got, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("sequence merge", func(t *testing.T) {
		source := "first: &first\n  FOO: first\n  ONLY_FIRST: one\nsecond: &second\n  FOO: second\n  ONLY_SECOND: two\nenv:\n  <<: [*first, *second]\n"
		if _, err := Decode[envMergeConfig]([]byte(source), func(value envMergeConfig) error {
			got, err := resolveEnvNode(&value.Env)
			if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "first", "ONLY_FIRST": "one", "ONLY_SECOND": "two"}) {
				t.Fatalf("merged env = %v, %v", got, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestDecodeEnvNullEdgeCases(t *testing.T) {
	t.Run("inline map", func(t *testing.T) {
		source := "env: {FOO: bar}\nEXTRA: null\n"
		_, err := Decode[envInlineMapConfig]([]byte(source), func(value envInlineMapConfig) error {
			extra := value.Extra["EXTRA"]
			_, err := resolveEnvNode(&extra)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "validation failed") {
			t.Fatalf("error = %v, want validation failed", err)
		}
	})

	t.Run("anonymous holder", func(t *testing.T) {
		_, err := Decode[envAnonConfig]([]byte("envanonholder:\n  env: null\n"), func(value envAnonConfig) error {
			_, err := resolveEnvNode(&value.Env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "validation failed") {
			t.Fatalf("error = %v, want validation failed", err)
		}
	})

	t.Run("ignored hidden and plain fields", func(t *testing.T) {
		if _, err := Decode[envInlineConfig]([]byte("env: null\nother: x\n"), func(value envInlineConfig) error {
			for _, env := range []*Node{&value.Inner.Env, &value.Ignored, &value.Plain, &value.hidden} {
				if _, err := resolveEnvNode(env); err != nil {
					return err
				}
			}
			return nil
		}); err == nil || !strings.Contains(err.Error(), "validation failed") {
			t.Fatalf("error = %v, want validation failed", err)
		}
		if _, err := Decode[envInlineConfig]([]byte("other: x\n"), func(value envInlineConfig) error {
			for _, env := range []*Node{&value.Inner.Env, &value.Ignored, &value.Plain, &value.hidden} {
				if _, err := resolveEnvNode(env); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("omitted and null containers", func(t *testing.T) {
		if _, err := Decode[envPointerConfig]([]byte("{}\n"), func(value envPointerConfig) error {
			if value.Nested != nil {
				t.Fatalf("nested = %#v", value.Nested)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := Decode[envPointerConfig]([]byte("nested: null\n"), func(value envPointerConfig) error {
			if value.Nested != nil {
				t.Fatalf("nested = %#v", value.Nested)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := Decode[envMapConfig]([]byte("entries: null\nvalues: null\n"), func(value envMapConfig) error {
			if value.Entries != nil || value.Values != nil {
				t.Fatalf("maps = %#v %#v", value.Entries, value.Values)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("pointer struct mapping", func(t *testing.T) {
		if _, err := Decode[envPointerConfig]([]byte("nested:\n  env:\n    FOO: bar\n"), func(value envPointerConfig) error {
			if value.Nested == nil {
				t.Fatal("nested pointer is nil")
			}
			got, err := resolveEnvNode(&value.Nested.Env)
			if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar"}) {
				t.Fatalf("pointer struct env = %v, %v", got, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("quoted merge key is not a merge", func(t *testing.T) {
		_, err := Decode[envDecodeConfig]([]byte("env: {\"<<\": value}\n"), func(value envDecodeConfig) error {
			_, err := resolveEnvNode(&value.Env)
			return err
		})
		if err == nil {
			t.Fatal("quoted merge key accepted")
		}
	})
}

func TestParseEnvRejectsShadowedInvalidMergeSource(t *testing.T) {
	const secret = "s3cr3t-shadowed"
	cases := []struct {
		name   string
		source string
	}{
		{
			name:   "shadowed integer value",
			source: "env: {<<: &base {FOO: 123}, FOO: ok}\n",
		},
		{
			name:   "shadowed tagged value",
			source: "env: {<<: &base {FOO: !custom " + secret + "}, FOO: ok}\n",
		},
		{
			name:   "shadowed null value",
			source: "env: {<<: &base {FOO: null}, FOO: ok}\n",
		},
		{
			name:   "nested shadowed value",
			source: "env: {<<: &base {<<: &inner {FOO: 1}, FOO: ok}, BAR: ok}\n",
		},
		{
			name:   "sequence merge shadowed value",
			source: "env: {<<: [&base {FOO: 1}], FOO: ok}\n",
		},
		{
			name:   "merge source scalar",
			source: "env: {<<: value, FOO: ok}\n",
		},
		{
			name:   "merge sequence non-mapping",
			source: "env: {<<: [value], FOO: ok}\n",
		},
		{
			name:   "merge source custom tag",
			source: "env: {<<: !custom {FOO: ok}}\n",
		},
		{
			name:   "merge source null",
			source: "env: {<<: null}\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Decode[envDecodeConfig]([]byte(tc.source), func(value envDecodeConfig) error {
				_, err := resolveEnvNode(&value.Env)
				return err
			})
			if err == nil || !strings.Contains(err.Error(), "validation failed") {
				t.Fatalf("error = %v, want validation failed", err)
			}
			if strings.Contains(err.Error(), secret) {
				t.Fatalf("error leaked secret: %v", err)
			}
		})
	}
}

func TestParseEnvRejectsCyclicMergeAliases(t *testing.T) {
	for _, tc := range []struct {
		name   string
		source string
	}{
		{name: "self merge mapping", source: "env: &self {<<: *self, FOO: bar}\n"},
		{name: "self merge sequence", source: "env: &self {<<: [*self], FOO: bar}\n"},
		{name: "self value alias", source: "env: &self {FOO: *self}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Decode[envDecodeConfig]([]byte(tc.source), func(value envDecodeConfig) error {
				_, err := resolveEnvNode(&value.Env)
				return err
			})
			if err == nil || !strings.Contains(err.Error(), "validation failed") {
				t.Fatalf("error = %v, want validation failed", err)
			}
		})
	}

	mergeKey := func() *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
	}
	mapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	mapping.Content = []*yaml.Node{
		mergeKey(),
		{Kind: yaml.AliasNode, Alias: mapping},
	}
	if _, err := ParseEnv(mapping); !errors.Is(err, errEnvAliasCycle) {
		t.Fatalf("mapping merge cycle error = %v, want cyclic", err)
	}

	sequenceMapping := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	alias := &yaml.Node{Kind: yaml.AliasNode, Alias: sequenceMapping}
	sequenceMapping.Content = []*yaml.Node{
		mergeKey(),
		{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{alias}},
	}
	if _, err := ParseEnv(sequenceMapping); !errors.Is(err, errEnvAliasCycle) {
		t.Fatalf("sequence merge cycle error = %v, want cyclic", err)
	}
}

func TestParseEnvBoundsAliasDAG(t *testing.T) {
	const depth = 30
	stringNode := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	mergeKey := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
	level := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		stringNode("K0"), stringNode("v0"),
	}}
	for i := 1; i <= depth; i++ {
		level = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			mergeKey,
			{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{
				{Kind: yaml.AliasNode, Alias: level},
				{Kind: yaml.AliasNode, Alias: level},
			}},
			stringNode(fmt.Sprintf("K%d", i)),
			stringNode(fmt.Sprintf("v%d", i)),
		}}
	}

	type result struct {
		env Env
		err error
	}
	done := make(chan result, 1)
	go func() {
		env, err := ParseEnv(level)
		done <- result{env: env, err: err}
	}()
	select {
	case got := <-done:
		if got.err != nil {
			t.Fatal(got.err)
		}
		values, err := got.env.Resolve()
		if err != nil {
			t.Fatal(err)
		}
		if len(values) != depth+1 {
			t.Fatalf("resolved %d values, want %d", len(values), depth+1)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ParseEnv alias DAG validation did not complete within bound")
	}
}

func TestParseEnvProgrammaticEdgeCases(t *testing.T) {
	stringNode := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	mappingNode := func(content ...*yaml.Node) yaml.Node {
		return yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: content}
	}
	t.Run("nil sequence child", func(t *testing.T) {
		node := mappingNode(stringNode("FOO"), &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{nil}})
		_, err := resolveEnvNode(&node)
		if err == nil || !strings.Contains(err.Error(), "value must be a string") {
			t.Fatalf("error = %v, want value must be a string", err)
		}
	})
	t.Run("duplicate merge keys", func(t *testing.T) {
		merge := func() *yaml.Node {
			return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
		}
		node := mappingNode(merge(), stringNode("one"), merge(), stringNode("two"))
		_, err := resolveEnvNode(&node)
		if err == nil || !strings.Contains(err.Error(), "duplicated") {
			t.Fatalf("error = %v, want duplicated", err)
		}
	})
	t.Run("plain merge key duplicate identity", func(t *testing.T) {
		merge := func() *yaml.Node {
			return &yaml.Node{Kind: yaml.ScalarNode, Value: "<<"}
		}
		target := mappingNode(stringNode("FOO"), stringNode("bar"))
		alias := &yaml.Node{Kind: yaml.AliasNode, Alias: &target}
		node := mappingNode(merge(), alias)
		got, err := resolveEnvNode(&node)
		if err != nil || !reflect.DeepEqual(got, map[string]string{"FOO": "bar"}) {
			t.Fatalf("merged env = %v, %v", got, err)
		}
	})
	t.Run("invalid merge value", func(t *testing.T) {
		merge := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
		node := mappingNode(merge, stringNode("not-a-map"))
		_, err := resolveEnvNode(&node)
		if err == nil || !strings.Contains(err.Error(), "mapping") {
			t.Fatalf("error = %v, want mapping", err)
		}
	})
	t.Run("kind and style fallback", func(t *testing.T) {
		key := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Style: yaml.DoubleQuotedStyle, Value: "<"}
		if isEnvMergeKey(key) {
			t.Fatal("quoted key classified as merge")
		}
		if !isEnvMergeKey(&yaml.Node{Kind: yaml.ScalarNode, Value: "<<"}) {
			t.Fatal("plain merge key not classified")
		}
		if isEnvMergeKey(&yaml.Node{Kind: yaml.SequenceNode}) {
			t.Fatal("sequence classified as merge")
		}
		if isEnvMergeKey(&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "<<"}) {
			t.Fatal("string-tagged key classified as merge")
		}
		if isEnvMergeKey(&yaml.Node{Kind: yaml.ScalarNode, Style: yaml.DoubleQuotedStyle, Value: "<<"}) {
			t.Fatal("quoted untagged key classified as merge")
		}
		if isEnvMergeKey(&yaml.Node{Kind: yaml.ScalarNode, Value: "FOO"}) {
			t.Fatal("plain non-merge key classified as merge")
		}
	})
}

func TestDecodeEnvAdditionalBranches(t *testing.T) {
	t.Run("opaque root", func(t *testing.T) {
		if _, err := Decode[acceptsYAML]([]byte("env: null\n"), func(acceptsYAML) error { return nil }); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("ignored only struct", func(t *testing.T) {
		if _, err := Decode[envOnlyIgnoredConfig]([]byte("name: x\n"), func(value envOnlyIgnoredConfig) error {
			_, err := resolveEnvNode(&value.hidden)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("node slice null", func(t *testing.T) {
		_, err := Decode[envPointerSliceConfig]([]byte("envs:\n  - null\n"), func(value envPointerSliceConfig) error {
			for _, env := range value.Envs {
				if _, err := resolveEnvNode(&env); err != nil {
					return err
				}
			}
			return nil
		})
		if err == nil || !strings.Contains(err.Error(), "validation failed") {
			t.Fatalf("error = %v, want validation failed", err)
		}
	})
	t.Run("node array null", func(t *testing.T) {
		_, err := Decode[envPointerArrayConfig]([]byte("items:\n  - env: null\n"), func(value envPointerArrayConfig) error {
			_, err := resolveEnvNode(&value.Items[0].Env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "validation failed") {
			t.Fatalf("error = %v, want validation failed", err)
		}
	})
	t.Run("node map null", func(t *testing.T) {
		_, err := Decode[envPointerMapConfig]([]byte("values:\n  FOO: null\n"), func(value envPointerMapConfig) error {
			env := value.Values["FOO"]
			_, err := resolveEnvNode(&env)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "validation failed") {
			t.Fatalf("error = %v, want validation failed", err)
		}
	})
}

type onceYAML struct {
	calls int
}

func (o *onceYAML) UnmarshalYAML(*yaml.Node) error {
	o.calls++
	return nil
}

type onceConfig struct {
	Env    Env      `yaml:"env"`
	Custom onceYAML `yaml:"custom"`
}

func TestDecodeCallsCustomUnmarshalerOnce(t *testing.T) {
	if _, err := Decode[onceConfig]([]byte("custom: {}\n"), func(value onceConfig) error {
		if value.Custom.calls != 1 {
			t.Fatalf("custom unmarshaler calls = %d, want 1", value.Custom.calls)
		}
		if _, err := value.Env.Resolve(); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

type onceRejectConfig struct {
	Env    Env          `yaml:"env"`
	Custom *rejectsYAML `yaml:"custom"`
}

func TestDecodeCustomUnmarshalerErrorWithEnvField(t *testing.T) {
	_, err := Decode[onceRejectConfig]([]byte("custom: {}\n"), func(onceRejectConfig) error {
		t.Fatal("validate called after decoding failed")
		return nil
	})
	if !errors.Is(err, errCustomDecode) || strings.Contains(err.Error(), "s3cr3t-value") {
		t.Fatalf("error = %v, want redacted custom decoder error", err)
	}
}

func TestParseEnvSharedMergeSequenceCaches(t *testing.T) {
	source := "env:\n  <<:\n    - <<: &shared [{A: one}]\n      B: two\n    - <<: *shared\n      C: three\n"
	if _, err := Decode[envDecodeConfig]([]byte(source), func(value envDecodeConfig) error {
		got, err := resolveEnvNode(&value.Env)
		if err != nil || !reflect.DeepEqual(got, map[string]string{"A": "one", "B": "two", "C": "three"}) {
			t.Fatalf("shared merge env = %v, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func TestParseEnvRejectsNestedSequenceValue(t *testing.T) {
	for _, source := range []string{"env: {FOO: [[bar]]}\n", "env: {FOO: [&seq [*seq]]}\n"} {
		if _, err := Decode[envDecodeConfig]([]byte(source), func(value envDecodeConfig) error {
			_, err := resolveEnvNode(&value.Env)
			return err
		}); err == nil {
			t.Fatalf("nested sequence env value accepted: %s", source)
		}
	}
}

func TestParseEnvSequenceValueDoesNotTraverse(t *testing.T) {
	stringNode := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	mappingNode := func(value *yaml.Node) *yaml.Node {
		return &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			stringNode("FOO"), value,
		}}
	}
	t.Run("nil child", func(t *testing.T) {
		node := mappingNode(&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{nil}})
		if _, err := ParseEnv(node); !errors.Is(err, errEnvValueString) {
			t.Fatalf("error = %v, want value string", err)
		}
	})
	t.Run("self alias", func(t *testing.T) {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		seq.Content = []*yaml.Node{{Kind: yaml.AliasNode, Alias: seq}}
		if _, err := ParseEnv(mappingNode(seq)); !errors.Is(err, errEnvValueString) {
			t.Fatalf("error = %v, want value string", err)
		}
	})
	t.Run("alias DAG", func(t *testing.T) {
		const depth = 30
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		for i := 0; i < depth; i++ {
			seq = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: []*yaml.Node{
				{Kind: yaml.AliasNode, Alias: seq},
				{Kind: yaml.AliasNode, Alias: seq},
			}}
		}
		type result struct{ err error }
		done := make(chan result, 1)
		go func() {
			_, err := ParseEnv(mappingNode(seq))
			done <- result{err: err}
		}()
		select {
		case got := <-done:
			if !errors.Is(got.err, errEnvValueString) {
				t.Fatalf("error = %v, want value string", got.err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("ParseEnv traversed invalid sequence alias DAG")
		}
	})
}

func TestParseEnvBoundsMergeDepth(t *testing.T) {
	const secret = "s3cr3t-deep"
	stringNode := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	mergeKey := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
	level := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
		stringNode("K"), stringNode(secret),
	}}
	for i := 0; i < 10001; i++ {
		level = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			mergeKey,
			{Kind: yaml.AliasNode, Alias: level},
		}}
	}
	_, err := ParseEnv(level)
	if err == nil {
		t.Fatal("deep merge chain accepted")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked secret: %v", err)
	}
}

func TestParseEnvBoundsAccumulatedEntries(t *testing.T) {
	const secret = "s3cr3t-entries"
	stringNode := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	mergeKey := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
	level := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i < 100; i++ {
		level.Content = append(level.Content,
			stringNode(fmt.Sprintf("L0_K%d", i)), stringNode(secret))
	}
	for depth := 1; depth <= 20; depth++ {
		content := []*yaml.Node{
			mergeKey,
			{Kind: yaml.AliasNode, Alias: level},
		}
		for i := 0; i < 100; i++ {
			content = append(content,
				stringNode(fmt.Sprintf("L%d_K%d", depth, i)), stringNode(secret))
		}
		level = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: content}
	}
	_, err := ParseEnv(level)
	if !errors.Is(err, errEnvMergeEntries) {
		t.Fatalf("error = %v, want entries limit", err)
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaked secret: %v", err)
	}
}

func TestParseEnvBoundsMergeWork(t *testing.T) {
	const secret = "s3cr3t-work"
	stringNode := func(value string) *yaml.Node {
		return &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: value}
	}
	mergeKey := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!merge", Value: "<<"}
	t.Run("mapping entries", func(t *testing.T) {
		content := make([]*yaml.Node, 0, 2*(maxEnvMergeWork+1))
		value := stringNode(secret)
		for i := 0; i <= maxEnvMergeWork; i++ {
			content = append(content, stringNode(fmt.Sprintf("K%d", i)), value)
		}
		node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: content}
		_, err := ParseEnv(node)
		if !errors.Is(err, errEnvMergeWork) {
			t.Fatalf("error = %v, want work limit", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret: %v", err)
		}
	})
	t.Run("merge sequence", func(t *testing.T) {
		source := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			stringNode("K"), stringNode(secret),
		}}
		alias := &yaml.Node{Kind: yaml.AliasNode, Alias: source}
		children := make([]*yaml.Node, 100001)
		for i := range children {
			children[i] = alias
		}
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: children}
		node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			mergeKey, seq,
		}}
		_, err := ParseEnv(node)
		if !errors.Is(err, errEnvMergeWork) {
			t.Fatalf("error = %v, want work limit", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret: %v", err)
		}
	})
	t.Run("merge source", func(t *testing.T) {
		const entries = 1000
		content := make([]*yaml.Node, 0, 2*entries)
		value := stringNode(secret)
		for i := 0; i < entries; i++ {
			content = append(content, stringNode(fmt.Sprintf("K%d", i)), value)
		}
		source := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: content}
		alias := &yaml.Node{Kind: yaml.AliasNode, Alias: source}
		children := make([]*yaml.Node, 17)
		for i := range children {
			children[i] = alias
		}
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Content: children}
		node := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
			mergeKey, seq,
		}}
		_, err := ParseEnv(node)
		if !errors.Is(err, errEnvMergeWork) {
			t.Fatalf("error = %v, want work limit", err)
		}
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("error leaked secret: %v", err)
		}
	})
}
