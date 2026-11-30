package server

import (
	"strconv"
	"strings"

	"github.com/Autumn-27/artex/db"
)

// Context mode is stored per profile in the generic settings table, so adding
// it needs no numbered migration (no checksum drift on existing installs).
// Key layout: llm_profile_context_mode.<profile id>. An absent/invalid value
// means "auto".
const llmContextModeSettingPrefix = "llm_profile_context_mode."

func profileContextStrategyKey(id int64) string {
	return llmContextModeSettingPrefix + strconv.FormatInt(id, 10)
}

// profileContextStrategy reads the saved "auto"|"local"|"cloud" override.
func profileContextStrategy(d *db.DB, id int64) string {
	if d == nil || id <= 0 {
		return "auto"
	}
	v, ok, err := d.GetSetting(profileContextStrategyKey(id))
	if err != nil || !ok {
		return "auto"
	}
	return normalizeLLMMode(v)
}

func normalizeLLMMode(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "local", "cloud":
		return strings.ToLower(strings.TrimSpace(v))
	default:
		return "auto"
	}
}

func (s *Server) persistProfileContextStrategy(d *db.DB, id int64, mode string) error {
	if d == nil || id <= 0 {
		return nil
	}
	mode = normalizeLLMMode(mode)
	if mode == "auto" {
		// Deleting keeps the settings table clean and restores detection.
		return d.DeleteSetting(profileContextStrategyKey(id))
	}
	return d.SetSetting(profileContextStrategyKey(id), mode)
}
