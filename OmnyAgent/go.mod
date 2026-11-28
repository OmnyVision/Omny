module omny.dev/agent

go 1.26.0

require (
	github.com/mattn/go-sqlite3 v1.14.33
	github.com/rs/zerolog v1.35.1
	golang.org/x/sys v0.50.0
	omny.dev/pkg v0.0.0
)

require (
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace omny.dev/pkg => ../omny-pkg
