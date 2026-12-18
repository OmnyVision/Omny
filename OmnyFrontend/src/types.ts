export interface Host {
  hostid: number
  name: string
  visible_name: string
  status: number
  flags: number
  description: string
  proxyid?: number | null
  created_at: string
  updated_at: string
}

export type FreshnessState = 'fresh' | 'late' | 'stale' | 'never_received' | 'disabled' | 'unknown'
export type AvailabilityState = 'available' | 'degraded' | 'unavailable' | 'unknown' | 'disabled'

// HostListItem — хост с агрегированным состоянием мониторинга (ответ GET /hosts).
export interface HostListItem extends Host {
  last_received_at: number
  expected_interval: number
  freshness: FreshnessState
  freshness_age: number
  availability: AvailabilityState
  received_metrics: number
  expected_metrics: number
  missing_metrics: number
  stale_metrics: number
  problem_count: number
  critical_problems: number
  templates: string[]
  groups: string[]
}

export interface Item {
  itemid: number
  hostid: number
  name: string
  key: string
  type: number
  value_type: number
  delay: string
  history: string
  trends: string
  units: string
  status: number
  template_id?: number | null
  origin?: string
  created_at: string
  updated_at: string
}

export interface Trigger {
  triggerid: number
  description: string
  expression: string
  priority: number
  status: number
  url: string
  template_id?: number | null
  created_at: string
  updated_at: string
}

export interface HistoryValue {
  itemid: number
  clock: number
  ns: number
  value_type: number
  value: string
}

export interface LogEntry {
  logid?: number
  hostid: number
  source: string
  clock: number
  ns?: number
  severity: string
  message: string
}

export interface Problem {
  eventid: number
  name: string
  severity: number
  acknowledged: number
  clock: number
}

export interface Dashboard {
  dashboardid: number
  name: string
  private: number
  created_at: string
  updated_at: string
}

export interface Widget {
  widgetid: number
  dashboardid: number
  type: string
  name: string
  config: Record<string, unknown>
}

export interface Service {
  serviceid: number
  name: string
  parentid?: number | null
  algorithm: number
  sortorder: number
  status: number
}

export interface FleetSummary {
  generated_at: number
  total_hosts: number
  fresh_hosts: number
  late_hosts: number
  stale_hosts: number
  never_received_hosts: number
  available_hosts: number
  degraded_hosts: number
  unavailable_hosts: number
  disabled_hosts: number
  open_problems: number
  last_ingest_at: number
}

export interface HostMonitoring {
  hostid: number
  name: string
  status: number
  last_received_at: number
  expected_interval: number
  freshness: FreshnessState
  freshness_age: number
  availability: AvailabilityState
  received_metrics: number
  expected_metrics: number
  missing_metrics: number
  stale_metrics: number
}

export interface MediaType {
  mediatypeid: number
  name: string
  type: string
  config: Record<string, unknown>
  status: number
  created_at: string
  updated_at: string
}

export interface Action {
  actionid: number
  name: string
  status: number
  esc_period: string
  created_at: string
  updated_at: string
}

export interface Alert {
  alertid: number
  eventid: number
  actionid: number
  mediatypeid?: number | null
  userid?: number | null
  escalation_id?: number | null
  status: number
  retries: number
  next_attempt_at: number
  last_error: string
  sent_at: number
  dedupe_key: string
  idempotency_key: string
  subject: string
  message: string
  created_at: string
}

export interface AlertDelivery {
  deliveryid: number
  alertid: number
  attempt: number
  status: number
  error: string
  sent_at: number
  escalation_step?: number
  created_at: string
}

export interface EscalationStep {
  stepid: number
  escalationid: number
  step: number
  delay: string
  delay_seconds: number
  operationtype: number
  mediatypeid?: number | null
  userid?: number | null
  send_to: string[]
  severity?: number | null
  subject: string
  message: string
}

export interface Escalation {
  escalationid: number
  name: string
  status: number
  repeat_interval: number
  created_at: string
  updated_at: string
}

export interface MaintenanceWindow {
  maintenanceid: number
  name: string
  active_since: number
  active_till: number
  timeperiodid?: number | null
  status: number
  created_at: string
  updated_at: string
}

export interface TimePeriod {
  timeperiodid: number
  name: string
  config: Record<string, unknown>
  created_at: string
  updated_at: string
}

export interface EventCorrelation {
  correlationid: number
  name: string
  conditions: Record<string, unknown>
  operations: Record<string, unknown>
  group_by: string
  group_key: string
  action: string
  status: number
  created_at: string
  updated_at: string
}

export interface EventSuppression {
  suppressionid: number
  name: string
  conditions: Record<string, unknown>
  item_id?: number | null
  host_id?: number | null
  trigger_id?: number | null
  tag_key?: string | null
  tag_value?: string | null
  active_until: number
  status: number
  created_at: string
  updated_at: string
}

export interface EventCorrelationLink {
  linkid: number
  correlationid: number
  root_eventid: number
  child_eventid: number
  created_at: string
}

export interface LLDRule {
  lld_ruleid: number
  hostid: number
  name: string
  key: string
  type: number
  delay: string
  status: number
  grace_period: number
  created_at: string
  updated_at: string
}

export interface ItemPrototype {
  prototypeid: number
  lld_ruleid: number
  name: string
  key: string
  type: number
  value_type: number
  delay: string
  units: string
  history: string
  trends: string
}

export interface DiscoveredObject {
  id: number
  lld_ruleid: number
  discovery_key: string
  macro_values: Record<string, string>
  generation: number
  first_seen: string
  last_seen: string
  state: string
}

export interface LLDRun {
  runid: number
  lld_ruleid: number
  created: number
  updated: number
  stale: number
  removed: number
  started_at: string
  finished_at?: string | null
}

export interface Template {
  templateid: number
  name: string
  description: string
  created_at: string
  updated_at: string
}

export interface TemplateVersion {
  versionid: number
  templateid: number
  version: number
  status: string
  config: Record<string, unknown>
  created_at: string
}

export interface TemplateMacro {
  templatemacroid: number
  templateid: number
  macro: string
  value: string
}

export interface EffectiveMacro {
  macro: string
  value: string
  origin: string
}

export interface EffectiveConfig {
  templateid: number
  name: string
  parents: string[]
  macros: EffectiveMacro[]
  items: Item[]
  triggers: Trigger[]
}
