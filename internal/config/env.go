package config

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/compose-spec/compose-go/v2/dotenv"
)

// Environment returns the process environment merged over the values in the
// env file, so that real environment variables win. path is the file given with
// --env-file; when empty, ./.env is read if it exists.
//
// The file is parsed with the same library Docker Compose uses for env_file, so
// both routes read it the same way.
func Environment(path string, environ []string) (env map[string]string, file string, err error) {
	env = make(map[string]string, len(environ))
	for _, kv := range environ {
		if k, v, ok := strings.Cut(kv, "="); ok && k != "" {
			env[k] = v
		}
	}

	explicit := path != ""
	if !explicit {
		path = ".env"
	}
	// The operator chooses the file.
	f, err := os.Open(path) // #nosec G304
	if err != nil {
		if !explicit && errors.Is(err, fs.ErrNotExist) {
			return env, "", nil
		}
		return nil, "", fmt.Errorf("opening env file: %w", err)
	}
	defer f.Close()

	values, err := dotenv.ParseWithLookup(f, func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
	if err != nil {
		// The parser quotes the offending line, which may hold a secret.
		return nil, "", fmt.Errorf("parsing env file %s: invalid syntax", path)
	}
	for k, v := range values {
		if _, ok := env[k]; !ok {
			env[k] = v
		}
	}
	return env, path, nil
}
