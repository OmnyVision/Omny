module omny.dev/gateway

go 1.26.0

require (
	github.com/gosnmp/gosnmp v1.47.0
	github.com/rs/zerolog v1.35.1
	go.etcd.io/bbolt v1.4.3
	google.golang.org/grpc v1.85.0
	omny.dev/pkg v0.0.0
	omny.dev/proto v0.0.0
)

require (
	github.com/mattn/go-colorable v0.1.14 // indirect
	github.com/mattn/go-isatty v0.0.20 // indirect
	golang.org/x/net v0.60.0 // indirect
	golang.org/x/sys v0.48.0 // indirect
	golang.org/x/text v0.42.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260817212433-ac3dfec99bb1 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace (
	omny.dev/pkg => ../OmnyPkg
	omny.dev/proto => ../OmnyProto
)
