package hmibuild

import (
	"encoding/json"
)

// ParseSvelte returns Svelte's modern syntax tree without executing any
// of the page's script, module imports or expressions.
func ParseSvelte(source, filename string) (json.RawMessage, error) {
	root, err := packRoot()
	if err != nil {
		return nil, err
	}
	c, err := sharedCompiler(root)
	if err != nil {
		return nil, err
	}
	return c.parse(source, filename)
}
