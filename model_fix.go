package main

import (
	"context"
	"log"
	"time"
)

// When a model the settings point at is deleted from LM Studio, chats and
// Pilot fail with "Failed to resolve model metadata". At startup, swap any
// such model for the best one still installed, so things keep working.

// fixMissingModels returns the settings with missing LM Studio models
// replaced, and whether anything changed. installed lists LM Studio's
// models; best is the model to use instead.
func fixMissingModels(st Settings, lmID string, installed []string, best string) (Settings, bool) {
	has := func(m string) bool {
		for _, k := range installed {
			if sameModelKey(k, m) {
				return true
			}
		}
		return false
	}
	changed := false
	for i := range st.Endpoints {
		if st.Endpoints[i].ID == lmID && st.Endpoints[i].Model != "" && !has(st.Endpoints[i].Model) {
			st.Endpoints[i].Model = ""
			changed = true
		}
	}
	if st.ActiveEndpoint == lmID && st.ActiveModel != "" && !has(st.ActiveModel) {
		st.ActiveModel = best
		changed = true
	}
	pilotOnLM := st.Pilot.EndpointID == lmID || (st.Pilot.EndpointID == "" && st.ActiveEndpoint == lmID)
	if pilotOnLM && st.Pilot.Model != "" && !has(st.Pilot.Model) {
		st.Pilot.Model = "" // Pilot then picks the best vision model itself
		changed = true
	}
	if pilotOnLM && st.Pilot.FastModel != "" && st.Pilot.FastModel != "auto" && st.Pilot.FastModel != "off" && !has(st.Pilot.FastModel) {
		st.Pilot.FastModel = "auto"
		changed = true
	}
	return st, changed
}

// checkModels runs fixMissingModels against LM Studio once it answers.
func (a *App) checkModels() {
	for _, ep := range a.GetSettings().Endpoints {
		if ep.Kind != "lmstudio" {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		models, err := lmStudioModels(ctx, ep)
		best, _, _ := lmStudioVisionModels(ctx, ep)
		cancel()
		if err != nil || len(models) == 0 {
			continue // not running, or nothing installed: leave settings alone
		}
		var keys []string
		for _, m := range models {
			if m.Type == "llm" {
				keys = append(keys, m.Key)
				if best == "" {
					best = m.Key
				}
			}
		}
		if len(keys) == 0 {
			continue
		}
		id := ep.ID
		var changed bool
		_, err = a.updateSettings(func(st *Settings) {
			*st, changed = fixMissingModels(*st, id, keys, best)
		})
		if err == nil && changed {
			log.Printf("models: replaced a model that's no longer in LM Studio with %s", best)
		}
	}
}
