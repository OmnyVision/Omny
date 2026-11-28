package zabbix

import "strings"

// ItemType сопоставляет строковый тип элемента данных Zabbix с числовым типом Omny.
// Возвращает -1 для неподдерживаемых типов.
func ItemType(s string) int {
	switch s {
	case "ZABBIX_PASSIVE":
		return 0
	case "SNMPv1", "SNMPv2c", "SNMPv3":
		return 1
	case "TRAP":
		return 2
	case "SIMPLE":
		return 3
	case "INTERNAL":
		return 5
	case "ZABBIX_ACTIVE":
		return 7
	case "CALCULATED":
		return 15
	case "AGGREGATE":
		return 16
	case "DEPENDENT":
		return 18
	case "HTTPAGENT":
		return 19
	default:
		return -1
	}
}

// ValueType сопоставляет строковый тип значения Zabbix с числовым типом Omny.
// Возвращает -1 для неподдерживаемых типов.
func ValueType(s string) int {
	switch s {
	case "FLOAT":
		return 0
	case "CHARACTER":
		return 1
	case "LOG":
		return 2
	case "UNSIGNED":
		return 3
	case "TEXT":
		return 4
	default:
		return -1
	}
}

// Priority сопоставляет строковый приоритет триггера Zabbix с числовым (0..5).
// Возвращает -1 для неизвестных значений.
func Priority(s string) int {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "NOT_CLASSIFIED", "NOTCLASSIFIED":
		return 0
	case "INFO", "INFORMATION":
		return 1
	case "WARNING":
		return 2
	case "AVERAGE":
		return 3
	case "HIGH":
		return 4
	case "DISASTER":
		return 5
	default:
		return -1
	}
}

// PreprocessingType сопоставляет строковый тип шага предобработки Zabbix
// с числовым типом Omny. Возвращает -1 для неподдерживаемых шагов.
func PreprocessingType(s string) int {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "MULTIPLIER":
		return 0
	case "JSONPATH":
		return 1
	case "XML_XPATH":
		return 2
	case "TRIM", "RTRIM", "LTRIM":
		return 3
	case "REGEX":
		return 4
	case "DELTA_VALUE":
		return 5
	case "DELTA_SPEED":
		return 6
	case "JAVASCRIPT":
		return 7
	case "PROMETHEUS_PATTERN":
		return 8
	case "THROTTLING":
		return 9
	case "VALIDATE_RANGE", "VALIDATE_REGEX", "VALIDATE_NOT_REGEX":
		return 10
	default:
		return -1
	}
}
