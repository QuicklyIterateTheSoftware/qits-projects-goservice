package contracts_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"testing"
	"time"

	"qits.wohlben.eu/qits-integrations-golib/contracts"
	"qits.wohlben.eu/qits-projects-goservice/internal/agentconfig"
	"qits.wohlben.eu/qits-projects-goservice/internal/app"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon"
	"qits.wohlben.eu/qits-projects-goservice/internal/daemon/daemontest"
	"qits.wohlben.eu/qits-projects-goservice/internal/desk"
	"qits.wohlben.eu/qits-projects-goservice/internal/desktriggers"
	"qits.wohlben.eu/qits-projects-goservice/internal/events"
	"qits.wohlben.eu/qits-projects-goservice/internal/testkit"
	daemongoldenmasters "qits.wohlben.eu/qits-workspace-daemon-golden-masters"
)

// The daemon states of the project-mode golden masters.
const (
	daemonHarnessesProbed = "a daemon whose harnesses were probed"
	daemonFrontDeskUp     = "a daemon whose front desk is running"
	daemonNamedAgentUp    = "a daemon whose named agent is running"
	daemonCallClient      = "internal/daemon.Host.call"
)

// Whether a row's service acts on the daemon's hello. The work after a hello
// runs in the background, and its look at the named agents (GET /named-agents)
// can reach the mock server during the row's own call (qits-4790): only a row
// about that work hears the hello.
const (
	hearsHello = true
	deafHello  = false
)

// daemonPact is this service's calls into a project desk daemon through its
// tunnel, built from qits-workspace-daemon's golden masters
// (qits.wohlben.eu/qits-workspace-daemon-golden-masters).
func daemonPact(t *testing.T) contracts.ConsumerPact {
	gm := contracts.MustReadGoldenMasters(t, daemongoldenmasters.FS, "qits-workspace-daemon")
	authHeader := map[string]string{"Authorization": "Bearer {apiToken}"}
	row := func(trigger contracts.Trigger, state, op string, consumes, anyLength []string,
		capability int, hello bool, seed func(context.Context, *testkit.Env, *desk.Service, string) error,
		call func(context.Context, *testkit.Env, *desk.Service, string, contracts.Operation) error,
	) contracts.GoldenRow {
		return contracts.GoldenRow{
			Trigger:        trigger,
			State:          state,
			OperationID:    op,
			Client:         daemonCallClient,
			RequestHeaders: authHeader,
			Consumes:       consumes,
			AnyLength:      anyLength,
			Call: func(ctx context.Context, base string, rec contracts.Operation) error {
				env, svc, projectID, err := daemonAt(t, base, rec, capability, hello, seed)
				if err != nil {
					return err
				}
				return call(ctx, env, svc, projectID, rec)
			},
		}
	}
	seedProject := func(ctx context.Context, env *testkit.Env, _ *desk.Service, projectID string) error {
		_, err := env.Deps.DB.Exec(ctx, `insert into project (id, name, slug) values ($1, 'Contract', 'contract')`, projectID)
		return err
	}
	return gm.Pact(t, "qits-projects-goservice", nil,
		// 1. AgentCapabilityRelay reads agents/available when a daemon says hello on an owned desk.
		row(contracts.OnSchedule("AgentCapabilityRelay.relay (on the daemon's Hello)"),
			daemonHarnessesProbed, "listAvailableAgents",
			[]string{
				"imageVersion", "reportedBy",
				"capabilities[].harness", "capabilities[].harnessVersion",
				"capabilities[].models[]", "capabilities[].modelsEnumerated",
				"capabilities[].effortSupported", "capabilities[].effortLevels[]",
				"capabilities[].authenticated", "capabilities[].authDetail",
				"capabilities[].probeFailed", "capabilities[].probeDetail",
			},
			[]string{"capabilities[].models", "capabilities[].effortLevels"},
			daemon.SessionsCapability, hearsHello,
			func(_ context.Context, _ *testkit.Env, svc *desk.Service, _ string) error {
				svc.Leases = &testkit.Leases{}
				return nil
			},
			func(ctx context.Context, env *testkit.Env, _ *desk.Service, projectID string, _ contracts.Operation) error {
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					caps, err := agentconfig.Service{D: env.Deps}.Capabilities(ctx)
					if err != nil {
						return err
					}
					for _, c := range caps {
						if c.ReportedBy == "project-agent/"+projectID && c.ImageVersion != "" {
							return nil
						}
					}
					time.Sleep(10 * time.Millisecond)
				}
				return fmt.Errorf("capability relay never recorded a report for %s", projectID)
			},
		),
		// 2. DeskTriggerSweep confirms a turn via POST /front-desk/turn.
		row(contracts.OnSchedule("DeskTriggerSweep.confirm (each sweep pass)"),
			daemonFrontDeskUp, "getFrontDeskTurn",
			[]string{"keptCommandId", "lastPromptAt", "queued", "takenAt"},
			nil,
			daemon.SessionsCapability, deafHello,
			nil,
			func(ctx context.Context, _ *testkit.Env, svc *desk.Service, projectID string, _ contracts.Operation) error {
				r := desk.Prompter{S: svc}.Turn(ctx, projectID, "desk trigger 00000000-0000-4000-8000-00000000fd03", nil)
				if r.Kind != desktriggers.TurnAnswered {
					return fmt.Errorf("turn reading came to %v: %s", r.Kind, r.Detail)
				}
				if r.TakenAt == nil || r.LastPromptAt == nil || r.KeptCommandID == "" {
					return fmt.Errorf("turn reading missing fields: %+v", r)
				}
				return nil
			},
		),
		// 3. DeskTriggerSweep submits a stalled turn via POST /front-desk/submit.
		row(contracts.OnSchedule("DeskTriggerSweep.confirm (each sweep pass)"),
			daemonFrontDeskUp, "submitFrontDesk",
			[]string{"submitted"},
			nil,
			daemon.SessionsCapability, deafHello,
			nil,
			func(ctx context.Context, _ *testkit.Env, svc *desk.Service, projectID string, _ contracts.Operation) error {
				detail := desk.Prompter{S: svc}.Submit(ctx, projectID)
				if detail != "" {
					return fmt.Errorf("submit failed: %s", detail)
				}
				return nil
			},
		),
		// 4. Prompting the front desk via POST /front-desk/prompt.
		row(contracts.OnOperation("promptFrontDesk"),
			daemonFrontDeskUp, "promptFrontDesk",
			[]string{"commandId", "delivered", "queued", "state"},
			nil,
			daemon.SessionsCapability, deafHello,
			nil,
			func(ctx context.Context, _ *testkit.Env, svc *desk.Service, projectID string, _ contracts.Operation) error {
				o := desk.Prompter{S: svc}.Prompt(ctx, projectID, "What is ready for dev?")
				if o.Kind != desktriggers.PromptDelivered || o.CommandID == nil || *o.CommandID == "" {
					return fmt.Errorf("prompt outcome came to %+v", o)
				}
				return nil
			},
		),
		// 5. Reading the front desk's last answer via GET /front-desk/last-answer.
		row(contracts.OnOperation("getFrontDeskLastAnswer"),
			daemonFrontDeskUp, "getFrontDeskLastAnswer",
			[]string{"commandId", "sessionId", "state"},
			nil,
			daemon.SessionsCapability, deafHello,
			seedProject,
			func(_ context.Context, env *testkit.Env, _ *desk.Service, projectID string, _ contracts.Operation) error {
				status, body := env.Call(t, http.MethodGet, "/projects/api/projects/"+projectID+"/front-desk/last-answer",
					env.Idp.Mint(t, "qits:system"), nil)
				if status != http.StatusOK {
					return fmt.Errorf("front-desk/last-answer answered %d: %s", status, body)
				}
				return nil
			},
		),
		// 6. Observing named agents on hello via GET /named-agents (the sole call without hitting front-desk/last-answer).
		row(contracts.OnOperation("listAgents"),
			daemonNamedAgentUp, "listNamedAgents",
			[]string{"agents[].commandId", "agents[].name", "agents[].sessionId", "agents[].state"},
			nil,
			daemon.NamedAgentsCapability, hearsHello,
			func(ctx context.Context, env *testkit.Env, _ *desk.Service, projectID string) error {
				if err := seedProject(ctx, env, nil, projectID); err != nil {
					return err
				}
				_, err := env.Deps.DB.Exec(ctx,
					`insert into named_agent (project_id, name, surface, created_at) values ($1, $2, $3, now())`,
					projectID, desk.UIBuilder.Name, desk.UIBuilder.Surface)
				return err
			},
			func(_ context.Context, env *testkit.Env, _ *desk.Service, _ string, _ contracts.Operation) error {
				deadline := time.Now().Add(5 * time.Second)
				for time.Now().Before(deadline) {
					if slices.Contains(env.Bus.Names(), events.NameNamedAgentStateChanged) {
						return nil
					}
					time.Sleep(10 * time.Millisecond)
				}
				return fmt.Errorf("named agent observer never published %s", events.NameNamedAgentStateChanged)
			},
		),
		// 7. Prompting a named agent via POST /named-agents/{name}/prompt.
		row(contracts.OnOperation("promptAgent"),
			daemonNamedAgentUp, "promptNamedAgent",
			[]string{"commandId", "delivered", "queued", "state"},
			nil,
			daemon.NamedAgentsCapability, deafHello,
			seedProject,
			func(ctx context.Context, _ *testkit.Env, svc *desk.Service, projectID string, _ contracts.Operation) error {
				reply, err := svc.PromptAgent(ctx, projectID, desk.UIBuilder, "Pitch a calmer header.")
				if err != nil {
					return err
				}
				if reply.Status != http.StatusOK || len(reply.Verbatim) == 0 {
					return fmt.Errorf("promptNamedAgent answered %d: %s %s", reply.Status, reply.Verbatim, reply.Message)
				}
				return nil
			},
		),
		// 8. Reading a named agent's last answer via GET /named-agents/{name}/last-answer.
		row(contracts.OnOperation("getAgentLastAnswer"),
			daemonNamedAgentUp, "getNamedAgentLastAnswer",
			[]string{"commandId", "sessionId", "state"},
			nil,
			daemon.NamedAgentsCapability, deafHello,
			nil,
			func(ctx context.Context, _ *testkit.Env, svc *desk.Service, projectID string, _ contracts.Operation) error {
				reply := svc.AgentLastAnswer(ctx, projectID, desk.UIBuilder)
				if reply.Status != http.StatusOK || len(reply.Verbatim) == 0 {
					return fmt.Errorf("AgentLastAnswer answered %d: %s %s", reply.Status, reply.Verbatim, reply.Message)
				}
				return nil
			},
		),
	)
}

// daemonAt runs the service with a fake daemon connected whose API proxies to
// the pact mock server at base; hello is whether it acts on the daemon's hello.
func daemonAt(t *testing.T, base string, rec contracts.Operation, capability int, hello bool,
	seed func(context.Context, *testkit.Env, *desk.Service, string) error,
) (*testkit.Env, *desk.Service, string, error) {
	t.Helper()
	projectID := rec.Params["projectId"]
	apiToken := rec.Params["apiToken"]
	env := testkit.StartWith(t, func(d *app.Deps) {
		d.Tokens = &testkit.Tokens{}
		if !hello {
			// A host of its own, which the desks do not listen to.
			svc := d.Desk.(*desk.Service)
			svc.Host = daemon.New(svc.Host.Token, svc.Host.Port, nil, d.Log)
		}
	})
	svc := env.Deps.Desk.(*desk.Service)
	svc.Host.Token = apiToken
	if seed != nil {
		if err := seed(context.Background(), env, svc, projectID); err != nil {
			return nil, nil, "", err
		}
	}
	target, err := url.Parse(base)
	if err != nil {
		return nil, nil, "", err
	}
	d := &daemontest.Daemon{
		Base:       env.URL,
		ProjectID:  projectID,
		Bearer:     env.Idp.Mint(t, "qits:system"),
		Capability: capability,
		API:        httputil.NewSingleHostReverseProxy(target),
	}
	if code := d.Connect(t); code != http.StatusSwitchingProtocols {
		return nil, nil, "", fmt.Errorf("the fake daemon was refused with %d", code)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if info, ok := svc.Host.Registry.Lookup(projectID); ok && info.CapabilityVersion == capability {
			return env, svc, projectID, nil
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil, nil, "", fmt.Errorf("the service never held the fake daemon for %s", projectID)
}
