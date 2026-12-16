---
title: Configuration primitives
description: Shared YAML and environment validation for Outelier tools.
---

## Environment overrides

Decode an environment field into a `config.Node` value and pass its address to
`config.ParseEnv`, then call `Resolve` to validate and copy the overrides. A
zero node represents an omitted field; a present YAML null is rejected. Do not
decode the field into a `*config.Node`: YAML decoding maps both omission and
explicit null to a nil pointer, so they cannot be distinguished.

Keys must be ASCII variable names. Values must be YAML strings and must not
contain NUL bytes. Each product is responsible for its own reserved-key rules.
Errors do not include environment keys or values.

Alias and merge resolution is bounded per environment mapping to 20,000 work
units and 5,000 accumulated entries, including ordinary entries. Exceeding a
limit is an error; callers must not interpret it as an empty environment.
