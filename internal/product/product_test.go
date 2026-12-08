package product

import (
	"strings"
	"testing"
)

func TestAgentRegistryHasUniqueIDsAndToolNames(t *testing.T) {
	ids := map[string]bool{}
	tools := map[string]bool{}
	for _, agent := range Agents {
		if agent.ID == "" {
			t.Fatal("agent has empty ID")
		}
		if ids[agent.ID] {
			t.Fatalf("duplicate agent ID %s", agent.ID)
		}
		ids[agent.ID] = true
		if agent.Title == "" || agent.Role == "" || agent.Color == "" || agent.Description == "" {
			t.Fatalf("agent %s has incomplete metadata", agent.ID)
		}
		tool := AgentToolName(agent.ID)
		if tools[tool] {
			t.Fatalf("duplicate tool name %s", tool)
		}
		tools[tool] = true
	}
	if len(AgentIDs()) != len(Agents) {
		t.Fatalf("AgentIDs length mismatch: got %d want %d", len(AgentIDs()), len(Agents))
	}
}

func TestForgeMCPToolName(t *testing.T) {
	server := AgentMCPServerName("frontend-programmer")
	tool := AgentToolName("frontend-programmer")
	got := ForgeMCPToolName(server, tool)
	want := "mcp_agent_workforce_mcp_frontend_programmer_tool_agent_workforce_frontend_programmer"
	if got != want {
		t.Fatalf("unexpected Forge MCP tool name: got %s want %s", got, want)
	}
}

func TestAgentRegistryIsCoordinatorPlusProgrammersOnly(t *testing.T) {
	if len(Agents) != 10 {
		t.Fatalf("unexpected agent count: got %d want 10", len(Agents))
	}
	if Agents[0].ID != CoordinatorAgentID {
		t.Fatalf("coordinator should be first registry entry, got %s", Agents[0].ID)
	}
	for _, agent := range Agents {
		if strings.Contains(agent.ID, "architect") || strings.Contains(strings.ToLower(agent.Title), "architect") {
			t.Fatalf("architect agent remains in registry: %#v", agent)
		}
		if agent.ID != CoordinatorAgentID && !strings.HasSuffix(agent.ID, "-programmer") {
			t.Fatalf("non-coordinator agent must be a programmer: %s", agent.ID)
		}
	}
}

func TestSpecialistAgentsExcludeCoordinator(t *testing.T) {
	specialists := SpecialistAgents()
	if len(specialists) != len(Agents)-1 {
		t.Fatalf("unexpected specialist count: got %d want %d", len(specialists), len(Agents)-1)
	}
	for _, agent := range specialists {
		if agent.ID == CoordinatorAgentID {
			t.Fatal("coordinator must not be exposed as a specialist")
		}
	}
}

func TestAgentByID(t *testing.T) {
	agent, ok := AgentByID("backend-programmer")
	if !ok {
		t.Fatal("backend-programmer not found")
	}
	if agent.Title != "Backend Programmer" {
		t.Fatalf("unexpected title: %s", agent.Title)
	}
	if _, ok := AgentByID("missing-agent"); ok {
		t.Fatal("unexpected match for missing agent")
	}
}
