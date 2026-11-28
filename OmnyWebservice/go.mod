module omny.dev/webservice

go 1.26

require (
	github.com/jung-kurt/gofpdf v1.16.2
	github.com/rs/zerolog v1.35.1
	golang.org/x/image v0.30.0
	omny.dev/pkg v0.0.0
)

replace omny.dev/pkg => ../OmnyPkg

require (
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	golang.org/x/sys v0.29.0 // indirect
	golang.org/x/text v0.28.0 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)
