package main

import (
	"fmt"
	"reflect"
	"sort"

	gateway "omny.dev/proto/gateway/v1"
	proxy "omny.dev/proto/proxy/v1"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Добавляет экспортируемые методы сообщения или интерфейса gRPC.
func addMethods(lines []string, owner string, t reflect.Type) []string {
	for i := 0; i < t.NumMethod(); i++ {
		method := t.Method(i)
		lines = append(lines, fmt.Sprintf("%s.%s %s", owner, method.Name, method.Type))
	}
	return lines
}

// Выводит доступные Go-клиентам поля, методы сообщений и интерфейсы сервисов.
func main() {
	var lines []string
	for _, file := range []protoreflect.FileDescriptor{proxy.File_proxy_proto, gateway.File_gateway_proto} {
		for i := 0; i < file.Messages().Len(); i++ {
			name := file.Messages().Get(i).FullName()
			message, err := protoregistry.GlobalTypes.FindMessageByName(name)
			if err != nil {
				panic(err)
			}
			ptr := reflect.TypeOf(message.New().Interface())
			t := ptr.Elem()
			owner := t.PkgPath() + "." + t.Name()
			lines = addMethods(lines, owner, ptr)
			for j := 0; j < t.NumField(); j++ {
				field := t.Field(j)
				if field.IsExported() {
					lines = append(lines, fmt.Sprintf("%s.%s %s", owner, field.Name, field.Type))
				}
			}
		}
	}
	for _, t := range []reflect.Type{
		reflect.TypeFor[proxy.ProxyServiceClient](), reflect.TypeFor[proxy.ProxyServiceServer](),
		reflect.TypeFor[gateway.GatewayServiceClient](), reflect.TypeFor[gateway.GatewayServiceServer](),
	} {
		lines = addMethods(lines, t.PkgPath()+"."+t.Name(), t)
	}
	sort.Strings(lines)
	for _, line := range lines {
		fmt.Println(line)
	}
}
