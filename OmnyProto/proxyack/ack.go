package proxyack

import (
	"fmt"

	proxyv1 "omny.dev/proto/proxy/v1"
)

// Проверка финального ответа партии до изменения очереди. Для пропущенного ID результат отсутствует.
func Validate(batchID string, sampleIDs []string, ack *proxyv1.SendDataResponse) (map[string]*proxyv1.SampleResult, error) {
	if batchID == "" || ack == nil || ack.BatchId != batchID {
		return nil, fmt.Errorf("unexpected acknowledgement batch %q for %q", ack.GetBatchId(), batchID)
	}
	expected := make(map[string]bool, len(sampleIDs))
	for _, id := range sampleIDs {
		if id == "" {
			return nil, fmt.Errorf("empty sample ID in batch %q", batchID)
		}
		expected[id] = true
	}
	results := make(map[string]*proxyv1.SampleResult, len(ack.Results))
	for _, result := range ack.Results {
		id := result.GetSampleId()
		if !expected[id] {
			return nil, fmt.Errorf("unexpected sample ID %q in batch %q", id, batchID)
		}
		if _, seen := results[id]; seen {
			return nil, fmt.Errorf("duplicate result for %q", id)
		}
		switch result.Status {
		case proxyv1.SampleResult_unspecified, proxyv1.SampleResult_stored, proxyv1.SampleResult_retry:
		case proxyv1.SampleResult_rejected:
			if result.Reason == "" {
				return nil, fmt.Errorf("missing rejection reason for %q", id)
			}
		default:
			return nil, fmt.Errorf("unknown status %d for %q", result.Status, id)
		}
		results[id] = result
	}
	return results, nil
}
