package factory

import "github.com/chasehammett/relay/internal/config"

// DefaultBlueprint is the zstack stage order for LARGE work: office hours,
// spec, plan review, a human check of the plan, the build, review, QA, and a
// human ship decision. small does the cheap writing stations and the first
// build; big reviews and takes over a build that came back.
func DefaultBlueprint(small, big string) config.Factory {
	return config.Factory{
		PlaybooksDir: "~/zstack/skills",
		WIP:          2,
		Stages: []config.Stage{
			{Name: "office-hours", Kind: config.StageAgent, Agent: small, Playbook: "zstack:office-hours"},
			{Name: "spec", Kind: config.StageAgent, Agent: small, Playbook: "zstack:spec"},
			{Name: "plan-review", Kind: config.StageAgent, Agent: big, Playbook: "zstack:autoplan",
				Pass: config.PassVerdict, OnFail: "spec"},
			{Name: "approve-plan", Kind: config.StageHuman, OnFail: "spec"},
			{Name: "build", Kind: config.StageRelay, Cascade: []string{small, big}},
			{Name: "review", Kind: config.StageAgent, Agent: big, Playbook: "zstack:review",
				Pass: config.PassVerdict, OnFail: "build"},
			{Name: "qa", Kind: config.StageAgent, Agent: big, Playbook: "zstack:qa",
				Pass: config.PassVerdict, OnFail: "build"},
			{Name: "ship", Kind: config.StageHuman},
		},
	}
}
