package config

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"gopkg.in/yaml.v3"
)

// Base — общие поля конфигурации сервисов Omny (логирование, TLS, профиль).
// Встраивается в Server и Proxy; поля продвигаются в YAML/JSON как `logging`, `tls` и `profile`.
type Base struct {
	Logging Logging `yaml:"logging" json:"logging"`
	TLS     TLS     `yaml:"tls" json:"tls"`
	Profile string  `yaml:"profile" json:"profile"` // development | production
}

// IsProduction сообщает, включён ли production-профиль (требует TLS).
func (b Base) IsProduction() bool {
	return strings.EqualFold(strings.TrimSpace(b.Profile), "production")
}

// Validator — контракт валидации конфигурации.
type Validator interface {
	Validate() error
}

// Validation накапливает ошибки валидации и возвращает их единым error
// через errors.Join (все ошибки видны, а не только первая).
type Validation struct {
	errs []error
}

// Add добавляет ошибку, если она не nil.
func (v *Validation) Add(err error) {
	if err != nil {
		v.errs = append(v.errs, err)
	}
}

// Addf добавляет форматированную ошибку.
func (v *Validation) Addf(format string, args ...any) {
	v.errs = append(v.errs, fmt.Errorf(format, args...))
}

// Err возвращает объединённую ошибку (nil, если ошибок нет).
func (v *Validation) Err() error {
	return errors.Join(v.errs...)
}

// Loader — единый загрузчик конфигурации: YAML + подстановка переменных окружения.
// Секреты передаются через ${VAR}, а не хранятся в файле.
type Loader struct {
	Path string
	Env  map[string]string
}

// Load читает YAML в dst, подставляя переменные окружения. Пустой Path не читает файл
// (вызывающая сторона обычно уже заполнила dst значениями по умолчанию).
func (l Loader) Load(dst any) error {
	if l.Path == "" {
		return nil
	}
	data, err := os.ReadFile(l.Path)
	if err != nil {
		return err
	}
	data = l.expand(data)
	return yaml.Unmarshal(data, dst)
}

// Validate вызывает Validate() у dst, если dst реализует Validator.
func (l Loader) Validate(dst any) error {
	if v, ok := dst.(Validator); ok {
		return v.Validate()
	}
	return nil
}

func (l Loader) expand(data []byte) []byte {
	lookup := func(key string) string {
		if l.Env != nil {
			if v, ok := l.Env[key]; ok {
				return v
			}
		}
		return os.Getenv(key)
	}
	return []byte(os.Expand(string(data), lookup))
}
