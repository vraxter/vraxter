package cli

import (
	"flag"
	"strings"
)

type boolFlagChecker interface {
	IsBoolFlag() bool
}

// parseFlagsInterleaved parses flags even when positional arguments appear
// before trailing flags (e.g. `vraxter skill run my-skill --input-file f.json`),
// returning the collected positional arguments in order. Honors `--` as explicit
// end-of-flags.
func parseFlagsInterleaved(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	rem := args
	for len(rem) > 0 {
		if err := fs.Parse(rem); err != nil {
			return nil, err
		}
		rest := fs.Args()
		if len(rest) == 0 {
			break
		}
		if rest[0] == "--" {
			pos = append(pos, rest[1:]...)
			break
		}
		pos = append(pos, rest[0])
		rem = rest[1:]
		// If next token is not a flag, continue collecting without re-parsing
		// until another flag is encountered.
		for len(rem) > 0 && !strings.HasPrefix(rem[0], "-") {
			pos = append(pos, rem[0])
			rem = rem[1:]
		}
		// Prevent unused interface warning while keeping standard flag semantics.
		var _ boolFlagChecker
	}
	return pos, nil
}
