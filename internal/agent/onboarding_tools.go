package agent

import "google.golang.org/genai"

// buildOnboardingTools returns the per-message tool surface for the
// onboarding agent. group_id is intentionally absent from every input
// schema — it's injected server-side from the inbound envelope (D8).
func buildOnboardingTools() []*genai.FunctionDeclaration {
	return []*genai.FunctionDeclaration{
		{
			Name:        "set_language",
			Description: "Lock the group's reply language. Can only be called once — language is permanent after the first call.",
			ParametersJsonSchema: schema(map[string]any{
				"language": map[string]any{
					"type":        "string",
					"enum":        []string{"he", "en"},
					"description": "Language code: 'he' for Hebrew, 'en' for English.",
				},
			}, "language"),
		},
		{
			Name:        "set_member",
			Description: "Add or update a member of the group. Up to 2 members per group (v1 limit). Idempotent on whatsapp_id — calling with an existing whatsapp_id updates the display name (and gender, if supplied).",
			ParametersJsonSchema: schema(map[string]any{
				"name": map[string]any{
					"type":        "string",
					"description": "Display name (e.g. 'Alice', 'Bob').",
				},
				"whatsapp_id": map[string]any{
					"type":        "string",
					"description": "WhatsApp phone in international format with no '+' (e.g. '972501234567').",
				},
				"gender": map[string]any{
					"type":        "string",
					"enum":        []string{"m", "f", "u"},
					"description": "Gender for Hebrew conjugation: 'm' (masculine), 'f' (feminine), 'u' (unknown). Optional — defaults to 'u' if omitted. Pass when inferable from the member's writing or known explicitly.",
				},
			}, "name", "whatsapp_id"),
		},
		{
			Name:        "set_timezone",
			Description: "Set the group's IANA timezone (e.g. 'Asia/Jerusalem', 'Europe/Berlin'). Used for daily digest scheduling.",
			ParametersJsonSchema: schema(map[string]any{
				"timezone": map[string]any{
					"type":        "string",
					"description": "IANA timezone identifier.",
				},
			}, "timezone"),
		},
		{
			Name:        "set_digest_hour",
			Description: "Set the hour of day (0-23) when the daily digest fires, in the group's timezone.",
			ParametersJsonSchema: schema(map[string]any{
				"hour": map[string]any{
					"type":        "integer",
					"description": "Hour 0..23 in the group's timezone.",
				},
			}, "hour"),
		},
		{
			Name:                 "complete_onboarding",
			Description:          "Finalize onboarding once language, members (1-2), timezone, and digest hour are all set. Refuses with the missing-field list if any required field is unset.",
			ParametersJsonSchema: schema(map[string]any{}),
		},
	}
}
