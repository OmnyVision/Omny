package api

import (
	"encoding/json"
	"net/http"

	"omny.dev/pkg/api"
	"omny.dev/pkg/zabbix"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// importTemplate импортирует шаблоны из XML-экспорта Zabbix.
// Тело: {"xml": "<...>", "dry_run": false}.
func (s *Server) importTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var body struct {
		XML    string `json:"xml"`
		DryRun bool   `json:"dry_run"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if body.XML == "" {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "xml is required"))
		return
	}

	exp, err := zabbix.Parse([]byte(body.XML))
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid xml: "+err.Error()))
		return
	}

	ir, report := zabbix.BuildIR(exp)

	if body.DryRun {
		writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"report": report}})
		return
	}

	imported := make([]store.ImportResult, 0, len(ir.Templates))
	for _, t := range ir.Templates {
		res, err := s.store.ImportTemplate(r.Context(), toStoreTemplate(t))
		if err != nil {
			writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
			return
		}
		// Сохраняем per-template отчёт о совместимости.
		perTemplate := report.ForTemplate(t.Name)
		if b, err := json.Marshal(perTemplate); err == nil {
			_ = s.store.SaveTemplateImportReport(r.Context(), res.TemplateID, b)
		}
		imported = append(imported, res)
		s.audit(r, "import", "template", &res.TemplateID, t.Name)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"result": map[string]any{
			"report":   report,
			"imported": imported,
		},
	})
}

// validateTemplate выполняет dry-run импорта и возвращает отчёт о совместимости.
func (s *Server) validateTemplate(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	var body struct {
		XML string `json:"xml"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if body.XML == "" {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "xml is required"))
		return
	}

	exp, err := zabbix.Parse([]byte(body.XML))
	if err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "invalid xml: "+err.Error()))
		return
	}

	_, report := zabbix.BuildIR(exp)
	writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"report": report}})
}

// getTemplateCompatibility возвращает сохранённый отчёт о совместимости шаблона.
func (s *Server) getTemplateCompatibility(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	id, ok := parseID(w, r)
	if !ok {
		return
	}
	report, err := s.store.GetTemplateImportReport(r.Context(), id)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	var out any
	if err := json.Unmarshal(report, &out); err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": out})
}

// toStoreTemplate преобразует IR-шаблон в данные импорта store.
func toStoreTemplate(t zabbix.IRTemplate) store.ImportTemplate {
	out := store.ImportTemplate{
		Name:        t.Name,
		Description: t.Description,
	}
	for _, it := range t.Items {
		out.Items = append(out.Items, store.ImportItem{
			Name:          it.Name,
			Key:           it.Key,
			Type:          it.Type,
			ValueType:     it.ValueType,
			Delay:         it.Delay,
			History:       it.History,
			Trends:        it.Trends,
			Units:         it.Units,
			Preprocessing: toModelPreprocessing(it.Preprocessing),
		})
	}
	for _, tr := range t.Triggers {
		out.Triggers = append(out.Triggers, store.ImportTrigger{
			Description: tr.Description,
			Expression:  tr.Expression,
			Priority:    tr.Priority,
		})
	}
	for _, m := range t.Macros {
		out.Macros = append(out.Macros, store.ImportMacro{Macro: m.Macro, Value: m.Value})
	}
	return out
}

func toModelPreprocessing(steps []zabbix.IRPreprocessingStep) []model.PreprocessingStep {
	out := make([]model.PreprocessingStep, 0, len(steps))
	for _, s := range steps {
		out = append(out, model.PreprocessingStep{Type: s.Type, Params: s.Params})
	}
	return out
}
