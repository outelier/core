// Package pathmatch matches slash-relative paths against glob patterns.
package pathmatch

import (
	"fmt"
	"regexp"
	"strings"
)

type patternSegment struct {
	globstar bool
	regex    *regexp.Regexp
}

// Match reports whether slashPath matches pattern. It does not access the
// filesystem. Braces select alternatives within one slash-separated segment;
// a brace alternative containing '/' is rejected rather than expanded across
// path segments.
func Match(pattern, slashPath string) (bool, error) {
	pathSegments, err := splitPath(slashPath)
	if err != nil {
		return false, err
	}
	patternSegments, err := compilePattern(pattern)
	if err != nil {
		return false, err
	}

	memo := make(map[[2]int]bool)
	var match func(int, int) bool
	match = func(patternIndex, pathIndex int) bool {
		key := [2]int{patternIndex, pathIndex}
		if result, ok := memo[key]; ok {
			return result
		}
		if patternIndex == len(patternSegments) {
			memo[key] = pathIndex == len(pathSegments)
			return memo[key]
		}

		segment := patternSegments[patternIndex]
		if segment.globstar {
			memo[key] = match(patternIndex+1, pathIndex) ||
				(pathIndex < len(pathSegments) && match(patternIndex, pathIndex+1))
			return memo[key]
		}
		if pathIndex < len(pathSegments) && segment.regex.MatchString(pathSegments[pathIndex]) {
			memo[key] = match(patternIndex+1, pathIndex+1)
		}
		return memo[key]
	}

	return match(0, 0), nil
}

func splitPath(value string) ([]string, error) {
	if value == "" || strings.HasPrefix(value, "/") || strings.HasSuffix(value, "/") || strings.Contains(value, "//") || strings.HasPrefix(value, "./") || value == "." {
		return nil, fmt.Errorf("pathmatch: path must be slash-relative: %q", value)
	}
	return strings.Split(value, "/"), nil
}

func compilePattern(pattern string) ([]patternSegment, error) {
	if pattern == "" || strings.HasPrefix(pattern, "/") || strings.HasSuffix(pattern, "/") || strings.Contains(pattern, "//") {
		return nil, fmt.Errorf("pathmatch: invalid pattern %q", pattern)
	}

	var segments []string
	start, braces := 0, 0
	for index, char := range pattern {
		switch char {
		case '{':
			braces++
		case '}':
			braces--
		case '/':
			if braces > 0 {
				return nil, fmt.Errorf("pathmatch: brace alternative contains '/': %q", pattern)
			}
			segments = append(segments, pattern[start:index])
			start = index + 1
		}
	}
	segments = append(segments, pattern[start:])

	compiled := make([]patternSegment, 0, len(segments))
	for _, segment := range segments {
		if segment == "**" {
			compiled = append(compiled, patternSegment{globstar: true})
			continue
		}
		regex, err := compileSegment(segment)
		if err != nil {
			return nil, fmt.Errorf("pathmatch: invalid segment %q: %w", segment, err)
		}
		compiled = append(compiled, patternSegment{regex: regex})
	}
	return compiled, nil
}

func compileSegment(pattern string) (*regexp.Regexp, error) {
	expression, _, _, err := parseExpression([]rune(pattern), 0, false)
	if err != nil {
		return nil, err
	}
	return regexp.Compile("^(?:" + expression + ")$")
}

func parseExpression(input []rune, index int, inBrace bool) (string, int, rune, error) {
	var expression strings.Builder
	for index < len(input) {
		switch input[index] {
		case '}':
			if inBrace {
				return expression.String(), index, '}', nil
			}
			return "", 0, 0, fmt.Errorf("unmatched closing brace")
		case ',':
			if inBrace {
				return expression.String(), index, ',', nil
			}
			expression.WriteString(regexp.QuoteMeta(","))
			index++
		case '{':
			alternative, next, err := parseBrace(input, index+1)
			if err != nil {
				return "", 0, 0, err
			}
			expression.WriteString(alternative)
			index = next
		case '*':
			expression.WriteString("[^/]*")
			index++
		case '?':
			expression.WriteString("[^/]")
			index++
		case '[':
			class, next, err := parseClass(input, index)
			if err != nil {
				return "", 0, 0, err
			}
			expression.WriteString(class)
			index = next
		case '\\':
			if index+1 >= len(input) {
				return "", 0, 0, fmt.Errorf("trailing escape")
			}
			expression.WriteString(regexp.QuoteMeta(string(input[index+1])))
			index += 2
		default:
			expression.WriteString(regexp.QuoteMeta(string(input[index])))
			index++
		}
	}
	return expression.String(), index, 0, nil
}

func parseBrace(input []rune, index int) (string, int, error) {
	var alternatives []string
	for {
		alternative, next, terminator, err := parseExpression(input, index, true)
		if err != nil {
			return "", 0, err
		}
		if alternative == "" {
			return "", 0, fmt.Errorf("empty brace alternative")
		}
		alternatives = append(alternatives, alternative)
		if terminator == '}' {
			return "(" + strings.Join(alternatives, "|") + ")", next + 1, nil
		}
		index = next + 1
	}
}

func parseClass(input []rune, index int) (string, int, error) {
	end := index + 1
	for end < len(input) {
		if input[end] == '\\' {
			end += 2
			continue
		}
		if input[end] == ']' {
			class := string(input[index : end+1])
			if class[1] == '!' {
				class = "[^" + class[2:]
			}
			if _, err := regexp.Compile(class); err != nil {
				return "", 0, fmt.Errorf("invalid character class %q: %w", class, err)
			}
			return class, end + 1, nil
		}
		end++
	}
	return "", 0, fmt.Errorf("unterminated character class")
}
