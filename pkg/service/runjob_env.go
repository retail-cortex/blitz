// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/retail-cortex/blitz/pkg/api"
	"github.com/retail-cortex/blitz/pkg/engine/workers"
	"github.com/retail-cortex/blitz/pkg/enterprise"
	"github.com/retail-cortex/blitz/pkg/urn"
)

// Job is one run of a job the organization's service runs (spec_009_jobs
// JB-10): what `blitzd run-job` reads from its environment, as the
// service's runner sets it.
type Job struct {
	// Service is the organization's service; Run and Secret the run's ID
	// and its own secret, traded for access tokens as the job's owner.
	Service, Run, Secret string
	// CloneURL is the workspace's, through the service; Name the job's.
	CloneURL, Name string
	// RunAs is the ID of the person the run acts as, its job's owner, and
	// Artifacts the name its files are kept under (spec_055_urns); either
	// may be unknown to an older service.
	RunAs     string
	Artifacts urn.Name
	// Resume is the session a paused run goes on in (spec_053 EN-43), with
	// the answer to what it asked (approve or deny), its note, and the
	// request answered.
	Resume, Answer, Note string
	Request              *enterprise.Request
	// Deadline is when the run must have ended.
	Deadline time.Time
}

// The environment a job's runner sets (the service's jobs.Env).
const (
	envService   = "BLITZ_SERVICE"
	envRun       = "BLITZ_RUN"
	envSecret    = "BLITZ_RUN_SECRET"
	envClone     = "BLITZ_CLONE_URL"
	envJob       = "BLITZ_JOB"
	envDeadline  = "BLITZ_DEADLINE"
	envRunAs     = "BLITZ_RUN_AS"
	envArtifacts = "BLITZ_ARTIFACTS"
	envResume    = "BLITZ_RESUME"
	envAnswer    = "BLITZ_ANSWER"
	envNote      = "BLITZ_ANSWER_NOTE"
	envRequest   = "BLITZ_REQUEST"
)

// JobFromEnv is the run getenv describes.
func JobFromEnv(getenv func(string) string) (Job, error) {
	j, err := parseRequiredJobEnv(getenv)
	if err != nil {
		return j, err
	}
	if err := parseJobIdentityEnv(getenv, &j); err != nil {
		return j, err
	}
	if err := parseJobResumeEnv(getenv, &j); err != nil {
		return j, err
	}
	if err := parseJobDeadlineEnv(getenv, &j); err != nil {
		return j, err
	}
	return j, nil
}

func parseRequiredJobEnv(getenv func(string) string) (Job, error) {
	j := Job{
		Service:  getenv(envService),
		Run:      getenv(envRun),
		Secret:   getenv(envSecret),
		CloneURL: getenv(envClone),
		Name:     getenv(envJob),
	}
	var missing []string
	for name, v := range map[string]string{envService: j.Service, envRun: j.Run, envSecret: j.Secret, envClone: j.CloneURL, envJob: j.Name} {
		if v == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return j, fmt.Errorf("not a job's run: %s unset", strings.Join(missing, ", "))
	}
	if !workers.ValidName(j.Name) {
		return j, fmt.Errorf("%s %q isn't a job's name", envJob, j.Name)
	}
	return j, nil
}

func parseJobIdentityEnv(getenv func(string) string, j *Job) error {
	j.RunAs = getenv(envRunAs)
	if j.RunAs != "" {
		if _, err := urn.New(urn.Users, j.RunAs); err != nil {
			return fmt.Errorf("%s %q isn't a person's ID", envRunAs, j.RunAs)
		}
	}
	if a := getenv(envArtifacts); a != "" {
		n, err := urn.Parse(a)
		if err != nil || n.Kind != urn.Artifacts || len(n.IDs) != 3 || n.Path != "" || n.IDs[2] != strings.ToLower(j.Run) {
			return fmt.Errorf("%s %q isn't this run's artifacts", envArtifacts, a)
		}
		j.Artifacts = n
	}
	return nil
}

func parseJobResumeEnv(getenv func(string) string, j *Job) error {
	j.Resume = getenv(envResume)
	if j.Resume == "" {
		return nil
	}
	if len(j.Artifacts.IDs) == 0 {
		// Its session is kept with its artifacts: without their name it
		// would start again from nothing.
		return fmt.Errorf("%s is set without %s: this service is too old to resume a paused run", envResume, envArtifacts)
	}
	j.Answer, j.Note = getenv(envAnswer), getenv(envNote)
	if j.Answer != "approve" && j.Answer != "deny" {
		return fmt.Errorf("%s %q: approve or deny", envAnswer, j.Answer)
	}
	var req enterprise.Request
	if err := json.Unmarshal([]byte(getenv(envRequest)), &req); err != nil || req.Tool == "" {
		return fmt.Errorf("%s isn't the request answered", envRequest)
	}
	j.Request = &req
	return nil
}

func parseJobDeadlineEnv(getenv func(string) string, j *Job) error {
	d := getenv(envDeadline)
	if d == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, d)
	if err != nil {
		return fmt.Errorf("%s %q isn't a time", envDeadline, d)
	}
	j.Deadline = t
	return nil
}

// sameRequest is whether req is the one answered.
func sameRequest(req api.ApprovalRequest, answered *enterprise.Request) bool {
	return answered != nil && req.Tool == answered.Tool && req.Detail == answered.Detail
}

// resumePrompt tells a paused run's agent how its request was answered.
func resumePrompt(j Job) string {
	what := fmt.Sprintf("%s: %s", j.Request.Tool, j.Request.Detail)
	note := ""
	if j.Note != "" {
		note = fmt.Sprintf(` They said: "%s".`, j.Note)
	}
	if j.Answer == "approve" {
		return fmt.Sprintf("Your job's owner approved your request (%s).%s Do it now, then go on with the job where you left off.", what, note)
	}
	return fmt.Sprintf("Your job's owner denied your request (%s).%s Go on without it: finish what you can, and say what you couldn't do.", what, note)
}
