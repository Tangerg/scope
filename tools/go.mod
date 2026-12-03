module github.com/Tangerg/scope/tools

go 1.27.4

require (
	github.com/Tangerg/scope/core v0.66.1-0.20261203160557-7f51f96af414
	github.com/Tangerg/scope/httpguard v0.0.0-20261203164609-1faf556e712c
	github.com/Tangerg/scope/jsonschema v0.0.0-20261203160557-7f51f96af414
	github.com/bluekeyes/go-gitdiff v0.9.0
	github.com/bmatcuk/doublestar/v4 v4.10.7
	github.com/go-resty/resty/v2 v2.17.2
	github.com/samber/lo v1.53.0
	golang.org/x/net v0.63.0
)

require (
	github.com/bahlo/generic-list-go v0.2.0 // indirect
	github.com/buger/jsonparser v1.6.1 // indirect
	github.com/invopop/jsonschema v0.14.0 // indirect
	github.com/pb33f/go-yaml v0.2.0 // indirect
	github.com/pb33f/ordered-map/v2 v2.3.2 // indirect
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.3 // indirect
	golang.org/x/text v0.44.0 // indirect
	golang.org/x/time v0.16.0 // indirect
)

retract v0.54.0 // File glob admission depended on ripgrep availability.
