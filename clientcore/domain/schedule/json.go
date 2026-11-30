package schedule

import (
	"bytes"
	"encoding/json"
)

// DecodeTaskList parses {"tasks": [...]} from a ScheduleResponse.result_json payload.
func DecodeTaskList(raw []byte) ([]*Task, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errEmptyListResponse
	}
	if trimmed[0] != '{' {
		return nil, errMalformedJSON
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, errMalformedJSON
	}
	rawTasks, ok := obj["tasks"]
	if !ok {
		return nil, errMissingTasksField
	}
	var tasks []*Task
	tasksTrimmed := bytes.TrimSpace(rawTasks)
	if !bytes.Equal(tasksTrimmed, []byte("null")) {
		if len(tasksTrimmed) == 0 || tasksTrimmed[0] != '[' {
			return nil, errMalformedJSON
		}
		if err := json.Unmarshal(tasksTrimmed, &tasks); err != nil {
			return nil, errMalformedJSON
		}
	}
	out := make([]*Task, 0, len(tasks))
	for _, t := range tasks {
		if t != nil && t.ID != "" {
			out = append(out, t)
		}
	}
	return out, nil
}

// DecodeTask parses a single Task JSON object from a mutation ScheduleResponse.result_json.
func DecodeTask(raw []byte) (*Task, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] != '{' && !bytes.HasPrefix(trimmed, []byte("null")) {
		return nil, errMalformedJSON
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	var t *Task
	if err := dec.Decode(&t); err != nil {
		return nil, errMalformedJSON
	}
	if len(bytes.TrimSpace(trimmed[dec.InputOffset():])) != 0 {
		return nil, errTrailingTaskJSON
	}
	if t == nil || t.ID == "" {
		return nil, nil
	}
	return t, nil
}

// EncodeSpec serializes a Spec to compact UTF-8 JSON with deterministic struct field order.
func EncodeSpec(s Spec) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(s); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte{'\n'}), nil
}
