package httpapi

import (
	"encoding/json"
	"math"
)

// recorderConfig mirrors src/lib/recorder.ts RecorderConfig.
type recorderConfig struct {
	ReplayEnabled     *bool   `json:"replayEnabled,omitempty"`
	HeatmapEnabled    *bool   `json:"heatmapEnabled,omitempty"`
	SampleRate        float64 `json:"sampleRate"`
	HeatmapSampleRate float64 `json:"heatmapSampleRate"`
	MaskLevel         string  `json:"maskLevel"`
	MaxDuration       int64   `json:"maxDuration"`
	BlockSelector     string  `json:"blockSelector"`
}

// getRecorderConfig ports getRecorderConfig(): only known keys survive, booleans
// must be exactly true, maxDuration is rounded, maskLevel is an enum.
func getRecorderConfig(value map[string]any) map[string]any {
	out := map[string]any{}
	if value == nil {
		return out
	}
	if v, ok := value["replayEnabled"].(bool); ok && v {
		out["replayEnabled"] = true
	}
	if v, ok := value["heatmapEnabled"].(bool); ok && v {
		out["heatmapEnabled"] = true
	}
	if v, ok := value["sampleRate"].(float64); ok {
		out["sampleRate"] = v
	}
	if v, ok := value["heatmapSampleRate"].(float64); ok {
		out["heatmapSampleRate"] = v
	}
	if v, ok := value["maskLevel"].(string); ok && (v == "strict" || v == "moderate") {
		out["maskLevel"] = v
	}
	if v, ok := value["maxDuration"].(float64); ok && !math.IsInf(v, 0) && !math.IsNaN(v) {
		out["maxDuration"] = math.Round(v)
	}
	if v, ok := value["blockSelector"].(string); ok {
		out["blockSelector"] = v
	}
	return out
}

// mergeRecorderConfig ports the update path:
//
//	getRecorderConfig(replayConfig === null ? {} : {...getRecorderConfig(current), ...(replayConfig ?? {})})
func mergeRecorderConfig(current json.RawMessage, patch map[string]any, patchIsNull bool) map[string]any {
	if patchIsNull {
		return getRecorderConfig(map[string]any{})
	}
	merged := map[string]any{}
	var cur map[string]any
	if len(current) > 0 {
		_ = json.Unmarshal(current, &cur)
	}
	for k, v := range getRecorderConfig(cur) {
		merged[k] = v
	}
	for k, v := range patch {
		merged[k] = v
	}
	return getRecorderConfig(merged)
}

// recorderEnabled ports getRecorderEnabled(): replayEnabled === true || heatmapEnabled === true.
func recorderEnabled(config map[string]any) bool {
	r, _ := config["replayEnabled"].(bool)
	h, _ := config["heatmapEnabled"].(bool)
	return r || h
}

// parseRecorderConfig ports getRecorderConfig(value) for responses.
func parseRecorderConfig(raw json.RawMessage) recorderConfig {
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	cfg := getRecorderConfig(m)
	out := recorderConfig{
		SampleRate:        0.15,
		HeatmapSampleRate: 0.15,
		MaskLevel:         "moderate",
		MaxDuration:       300000,
		BlockSelector:     "",
	}
	if v, ok := cfg["replayEnabled"].(bool); ok {
		out.ReplayEnabled = &v
	}
	if v, ok := cfg["heatmapEnabled"].(bool); ok {
		out.HeatmapEnabled = &v
	}
	if v, ok := cfg["sampleRate"].(float64); ok {
		out.SampleRate = v
	}
	if v, ok := cfg["heatmapSampleRate"].(float64); ok {
		out.HeatmapSampleRate = v
	}
	if v, ok := cfg["maskLevel"].(string); ok {
		out.MaskLevel = v
	}
	if v, ok := cfg["maxDuration"].(float64); ok {
		out.MaxDuration = int64(v)
	}
	if v, ok := cfg["blockSelector"].(string); ok {
		out.BlockSelector = v
	}
	return out
}
