# Core usage

## Run a command

```go
package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/outelier/core/execx"
)

func main() {
	ctx := context.Background()
	err := execx.Run(ctx, execx.Command{
		Argv: []string{"go", "version"},
		Dir:  ".",
		Env:  []string{"OUTELIER_MODE=example"},
	}, execx.Streams{
		In:  nil,
		Out: os.Stdout,
		Err: os.Stderr,
	})
	if err == nil {
		return
	}

	var exitErr *execx.ExitError
	if errors.As(err, &exitErr) {
		fmt.Fprintf(os.Stderr, "exit code %d, stderr: %q\n", exitErr.Code, exitErr.Stderr)
		return
	}
	if errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "command canceled")
		return
	}

}
```

## Split batches without a shell

```go
package main

import (
	"fmt"
	"log"

	"github.com/outelier/core/execx"
)

func main() {
	argv := []string{"tool", "upload", "--path", "{path}"}
	batches, err := execx.Batch(argv, "{path}", []string{"a.txt", "b.txt", "c.txt"}, 128)
	if err != nil {
		log.Fatal(err)
	}
	for _, batch := range batches {
		fmt.Println(batch)
	}
}
```

## Discover and use a Git repository

```go
package main

import (
	"context"
	"fmt"
	"log"

	"github.com/outelier/core/gitx"
)

func main() {
	repository, err := gitx.Discover(context.Background(), ".")
	if err != nil {
		log.Fatal(err)
	}
	status, err := repository.Run(context.Background(), "status", "--short")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("root=%s git-dir=%s index=%s\n%s", repository.Root, repository.GitDir, repository.IndexPath, status)
}
```

## Match slash-relative paths

```go
package main

import (
	"fmt"
	"log"

	"github.com/outelier/core/pathmatch"
)

func main() {
	for _, example := range []struct {
		pattern string
		path    string
	}{
		{pattern: "**/*.go", path: "main.go"},
		{pattern: "web/**/*.{js,ts,tsx}", path: "web/a.ts"},
	} {
		matched, err := pathmatch.Match(example.pattern, example.path)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(matched)
	}
}
```

## Hold a process-safe lease

```go
package main

import (
	"log"

	"github.com/outelier/core/lockx"
)

func main() {
	lease, err := lockx.Acquire(".outelier/example.lock")
	if err != nil {
		if err == lockx.ErrHeld {
			log.Fatal("another process holds the lease")
		}
		log.Fatal(err)
	}
	defer lease.Close()

	// Perform the owned transaction while the lease is held.
}
```

## Verify a distribution manifest

```go
package main

import (
	"log"
	"os"

	"github.com/outelier/core/dist"
)

func main() {
	file, err := os.Open("dist/artifacts.json")
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()
	manifest, err := dist.ReadManifest(file)
	if err != nil {
		log.Fatal(err)
	}
	if err := dist.Verify(".", "dist", manifest); err != nil {
		log.Fatal(err)
	}
}
```
