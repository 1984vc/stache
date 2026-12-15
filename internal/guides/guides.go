package guides

import _ "embed"

//go:embed stache-apps.md
var AppsSkillMarkdown string

type Guide struct {
	Topic       string
	URI         string
	HTTPPath    string
	Name        string
	Description string
	MimeType    string
	Content     string
}

// All returns the embedded agent guides/skills served over HTTP and MCP.
func All() []Guide {
	return []Guide{
		{
			Topic:       "apps",
			URI:         "stache://guides/apps",
			HTTPPath:    "/skills/stache-apps/SKILL.md",
			Name:        "Stache Interactive HTML + SQLite Apps Skill",
			Description: "Complete guide and zero-build single-file HTML + SQLite starter kit for building interactive apps hosted on Stache (/s/<bucket>/<dir>/index.html).",
			MimeType:    "text/markdown",
			Content:     AppsSkillMarkdown,
		},
	}
}

func ByTopic(topic string) (Guide, bool) {
	if topic == "" {
		topic = "apps"
	}
	for _, g := range All() {
		if g.Topic == topic {
			return g, true
		}
	}
	return Guide{}, false
}

func ByURI(uri string) (Guide, bool) {
	for _, g := range All() {
		if g.URI == uri {
			return g, true
		}
	}
	return Guide{}, false
}
