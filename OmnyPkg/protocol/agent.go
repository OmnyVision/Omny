package protocol

import "strings"

// NotSupportedPrefix — префикс, помечающий неподдерживаемый ключ элемента в ответе.
const NotSupportedPrefix = "ZBX_NOTSUPPORTED"

// ResponseSuccess — стандартное значение "success" в ответах протокола.
const ResponseSuccess = "success"

// RequestType идентифицирует известный запрос активного протокола.
type RequestType string

const (
	// RequestActiveChecks — запрос рукопожатия "active checks".
	RequestActiveChecks RequestType = "active checks"
	// RequestAgentData — запрос "agent data", несущий собранные значения.
	RequestAgentData RequestType = "agent data"
	// RequestSenderData — запрос "sender data" от zabbix_sender/trapper.
	RequestSenderData RequestType = "sender data"
	// RequestLogData — запрос "log data", несущий записи логов ВМ.
	RequestLogData RequestType = "log data"
)

// ParseRequestType сопоставляет строку запроса с известным RequestType, или "" если неизвестен.
func ParseRequestType(request string) RequestType {
	switch request {
	case string(RequestActiveChecks):
		return RequestActiveChecks
	case string(RequestAgentData):
		return RequestAgentData
	case string(RequestSenderData):
		return RequestSenderData
	case string(RequestLogData):
		return RequestLogData
	default:
		return ""
	}
}

// PassiveRequest отправляется сервером агенту для пассивной проверки.
type PassiveRequest struct {
	Request string `json:"request"` // ключ элемента, например "system.cpu.load[all,avg1]"
}

// PassiveResponse — ответ агента на пассивный запрос.
type PassiveResponse struct {
	Response string `json:"response"`
}

// ActiveChecksRequest отправляется активным агентом для запроса списка своих проверок.
type ActiveChecksRequest struct {
	Request      string `json:"request"` // "active checks"
	Host         string `json:"host"`
	HostMetadata string `json:"host_metadata,omitempty"`
}

// ActiveCheckItem описывает одну активную проверку, возвращаемую агенту.
type ActiveCheckItem struct {
	ItemID      uint64 `json:"itemid,omitempty"`
	Key         string `json:"key"`
	Delay       string `json:"delay"`
	LastLogSize int64  `json:"lastlogsize,omitempty"`
	Mtime       int64  `json:"mtime,omitempty"`
}

// ActiveChecksResponse — ответ сервера на запрос "active checks".
type ActiveChecksResponse struct {
	LogsAddress           string            `json:"logs_address,omitempty"`
	SupportsLogResults    bool              `json:"supports_log_results,omitempty"`
	SupportsSampleResults bool              `json:"supports_sample_results,omitempty"`
	Response              string            `json:"response"` // "success"
	Data                  []ActiveCheckItem `json:"data,omitempty"`
}

// AgentData — одно собранное значение, отправленное активным агентом.
type AgentData struct {
	ItemID      uint64 `json:"itemid,omitempty"`
	SampleID    string `json:"sample_id,omitempty"`
	Host        string `json:"host"`
	Key         string `json:"key"`
	Value       string `json:"value"`
	Clock       int64  `json:"clock,omitempty"`
	NS          int64  `json:"ns,omitempty"`
	LastLogSize int64  `json:"lastlogsize,omitempty"`
	Mtime       int64  `json:"mtime,omitempty"`
	LogEventID  int    `json:"logeventid,omitempty"`
	Severity    int    `json:"severity,omitempty"`
	Source      string `json:"source,omitempty"`
	Timestamp   int64  `json:"timestamp,omitempty"`
}

// AgentDataRequest отправляется активным агентом с собранными значениями.
type AgentDataRequest struct {
	BatchID string      `json:"batch_id,omitempty"`
	Request string      `json:"request"` // "agent data"
	Session string      `json:"session,omitempty"`
	Host    string      `json:"host"`
	Data    []AgentData `json:"data"`
}

// SenderData — одно значение trapper, отправленное zabbix_sender.
type SenderData struct {
	SampleID string `json:"sample_id,omitempty"`
	Host     string `json:"host"`
	Key      string `json:"key"`
	Value    string `json:"value"`
	Clock    int64  `json:"clock,omitempty"`
	NS       int64  `json:"ns,omitempty"`
}

// SenderDataRequest отправляется элементами zabbix_sender / trapper.
type SenderDataRequest struct {
	BatchID string       `json:"batch_id,omitempty"`
	Request string       `json:"request"` // "sender data"
	Data    []SenderData `json:"data"`
}

// LogEntry — одна запись лога ВМ.
type LogEntry struct {
	SampleID string `json:"sample_id,omitempty"`
	Host     string `json:"host"`
	Source   string `json:"source"`          // вид лога: auth, syslog, nginx...
	Clock    int64  `json:"clock,omitempty"` // epoch-секунды
	NS       int64  `json:"ns,omitempty"`
	Severity string `json:"severity,omitempty"` // DEBUG|INFO|WARN|ERROR|CRIT
	Message  string `json:"message"`
}

// LogDataRequest отправляется активным агентом с записями логов.
type LogDataRequest struct {
	BatchID string     `json:"batch_id,omitempty"`
	Request string     `json:"request"` // "log data"
	Host    string     `json:"host"`
	Data    []LogEntry `json:"data"`
}

// Результат приёма одного измерения.
type SampleResult struct {
	SampleID string `json:"sample_id"`
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
}

// InfoResponse — общий ответ "success" со статистикой обработки.
type InfoResponse struct {
	Results  []SampleResult `json:"results,omitempty"`
	BatchID  string         `json:"batch_id,omitempty"`
	Response string         `json:"response"` // "success"
	Info     string         `json:"info,omitempty"`
}

// IsNotSupported сообщает, указывает ли значение ответа на неподдерживаемый ключ.
func IsNotSupported(response string) bool {
	return strings.HasPrefix(response, NotSupportedPrefix)
}

// IsJSON сообщает, похожи ли данные на JSON-сообщение (начинаются с '{').
// Используется для определения plain-text fallback для агентов старше 3.4.
func IsJSON(data []byte) bool {
	for _, b := range data {
		switch b {
		case ' ', '\t', '\r', '\n':
			continue
		case '{':
			return true
		default:
			return false
		}
	}
	return false
}

// EncodePlainRequest кодирует пассивный запрос в устаревшем plain-протоколе.
func EncodePlainRequest(key string) []byte {
	return []byte(key + "\n")
}

// DecodePlainResponse убирает завершающий перевод строки из plain-ответа.
func DecodePlainResponse(data []byte) string {
	return strings.TrimRight(string(data), "\r\n")
}
