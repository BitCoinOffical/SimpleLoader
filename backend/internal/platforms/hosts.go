// Package platforms owns the exact user-facing host list. The static page
// generator uses this same JSON. Network egress is authorized separately.
package platforms

import (
	_ "embed"
	"encoding/json"
)

//go:embed hosts.json
var registry []byte
var names = make(map[string]string)

func init() {
	var groups map[string][]string
	if err := json.Unmarshal(registry, &groups); err != nil {
		panic(err)
	}
	for label, hosts := range groups {
		for _, host := range hosts {
			if names[host] != "" || label == "" || host == "" {
				panic("invalid or duplicate platform host: " + host)
			}
			names[host] = label
		}
	}
}

// Name expects a lower-case hostname without port or trailing dot.
func Name(host string) string { return names[host] }
