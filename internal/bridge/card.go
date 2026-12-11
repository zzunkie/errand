// Package bridge maps an errand realm onto the A2A protocol.
package bridge

import (
	"github.com/a2aproject/a2a-go/v2/a2a"
	"strconv"

	"github.com/zzunkie/errand/internal/errandrealm"
)

// TypedSkillsExtension is the URI of the card extension that carries each
// skill's input as a JSON Schema. The realm enforces the same schema on
// chain; the schema in the card is for the client's convenience.
const TypedSkillsExtension = "https://github.com/zzunkie/errand/blob/main/docs/typed-skills.md"

// AgentCard builds the A2A card from the realm's on-chain card.
func AgentCard(c *errandrealm.Card, r *errandrealm.Realm, invokeURL string, bearer bool) *a2a.AgentCard {
	schemas := map[string]any{}
	modes := map[string]any{}
	skills := make([]a2a.AgentSkill, 0, len(c.Skills))
	prices := map[string]any{}
	for _, s := range c.Skills {
		tags := s.Tags
		if tags == nil {
			tags = []string{}
		}
		desc := s.Description
		if s.Price > 0 {
			prices[s.ID] = strconv.FormatInt(s.Price, 10) + "ugnot"
			desc += " Costs " + GNOT(s.Price) + " per task: the bridge sends it with SubmitTask, the realm holds it in the task's escrow address, " +
				"pays it to the worker when the task completes and refunds it if the task fails, is rejected or is canceled."
		}
		skills = append(skills, a2a.AgentSkill{
			ID:          s.ID,
			Name:        s.Name,
			Description: desc,
			Tags:        tags,
			Examples:    s.Examples,
			InputModes:  []string{"application/json", "text/plain"},
			OutputModes: []string{"text/plain"},
		})
		schemas[s.ID] = InputSchema(s)
		if s.Sync {
			modes[s.ID] = "sync"
		} else {
			modes[s.ID] = "async"
		}
	}
	card := &a2a.AgentCard{
		Name:        c.Name,
		Description: c.Description + " Runs on Gno.land: tasks, inputs and results are recorded in the realm " + r.Path + ".",
		Version:     c.Version,
		SupportedInterfaces: []*a2a.AgentInterface{
			a2a.NewAgentInterface(invokeURL, a2a.TransportProtocolJSONRPC),
		},
		DocumentationURL:   r.HomeURL(),
		Provider:           &a2a.AgentProvider{Org: "errand on gno.land", URL: r.HomeURL()},
		DefaultInputModes:  []string{"application/json", "text/plain"},
		DefaultOutputModes: []string{"text/plain"},
		Capabilities: a2a.AgentCapabilities{
			Streaming: true,
			Extensions: []a2a.AgentExtension{{
				URI:         TypedSkillsExtension,
				Description: "Each skill takes a JSON object input. Send a data part {\"skill\": <id>, \"input\": {...}}. The realm checks the input on chain against this schema before it stores the task.",
				Params: map[string]any{
					"realm":   r.Path,
					"schemas": schemas,
					"modes":   modes,
					"prices":  prices,
				},
			}},
		},
		Skills: skills,
	}
	if bearer {
		card.SecuritySchemes = a2a.NamedSecuritySchemes{
			"bearer": a2a.HTTPAuthSecurityScheme{Scheme: "Bearer", Description: "token printed by errand-bridge at start"},
		}
		card.SecurityRequirements = a2a.SecurityRequirementsOptions{{"bearer": {}}}
	}
	return card
}

// InputSchema renders a skill's fields as a JSON Schema object.
func InputSchema(s errandrealm.Skill) map[string]any {
	props := map[string]any{}
	required := []string{}
	for _, f := range s.Input {
		p := map[string]any{}
		if f.Description != "" {
			p["description"] = f.Description
		}
		switch f.Type {
		case "string":
			p["type"] = "string"
			max := f.MaxLength
			if max == 0 {
				max = 256
			}
			p["maxLength"] = max
			if len(f.Enum) > 0 {
				p["enum"] = f.Enum
			}
		case "integer":
			p["type"] = "integer"
			if f.HasRange {
				p["minimum"] = f.Min
				p["maximum"] = f.Max
			}
		case "boolean":
			p["type"] = "boolean"
		case "address":
			p["type"] = "string"
			p["pattern"] = "^g1[0-9a-z]{38}$"
		}
		props[f.Name] = p
		if f.Required {
			required = append(required, f.Name)
		}
	}
	return map[string]any{
		"type":                 "object",
		"properties":           props,
		"required":             required,
		"additionalProperties": false,
	}
}
