// Package storefront embeds the synthetic acceptance plan for an offline demo.
package storefront

import _ "embed"

//go:embed guard.yaml
var YAML []byte

//go:embed catalog.csv
var CSV []byte
