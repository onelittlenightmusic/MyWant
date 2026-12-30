package server

import (
	"encoding/json"
	"log"

	mywant "mywant/engine/core"

	ws "github.com/onelittlenightmusic/want-spec"
)

// Agents and capabilities made through the API (createAgent, createCapability,
// an apply) are kept in resources.db (core/resource_db.go), one row each, and
// registered again at the next start — over what came with the server or a
// custom. They were kept in memory only, gone at every start.

// keptAgentDoc is an agent as its row holds it: its document.
type keptAgentDoc struct {
	APIVersion   string            `json:"apiVersion"`
	Kind         string            `json:"kind"`
	Name         string            `json:"name"`
	Type         string            `json:"type"`
	Capabilities []string          `json:"capabilities"`
	Labels       map[string]string `json:"labels,omitempty"`
}

// newDataAgent is an agent of only a name, a type and capabilities.
func newDataAgent(name, typ string, capabilities []string, labels map[string]string) mywant.Agent {
	base := mywant.BaseAgent{Name: name, Capabilities: capabilities, Type: mywant.AgentType(typ), Labels: labels}
	if typ == "do" {
		return &mywant.DoAgent{BaseAgent: base}
	}
	return &mywant.MonitorAgent{BaseAgent: base}
}

// keepAgent writes an agent made through the API into its row.
func keepAgent(a mywant.Agent) {
	b, _ := json.Marshal(keptAgentDoc{APIVersion: ws.ResourceAPIVersion, Kind: ws.AgentKind,
		Name: a.GetName(), Type: string(a.GetType()), Capabilities: a.GetCapabilities(), Labels: a.GetLabels()})
	keptPut("agents", a.GetName(), b)
}

// keepCapability writes a capability made through the API into its row.
func keepCapability(c mywant.Capability) {
	b, _ := json.Marshal(typed(ws.CapabilityKind, c))
	keptPut("capabilities", c.Name, b)
}

func keptPut(table, id string, data []byte) {
	t, err := mywant.ResourceTable(table)
	if err == nil {
		err = t.Put(id, data)
	}
	if err != nil {
		log.Printf("[WARN] keeping %s %s: %v", table, id, err)
	}
}

func keptDelete(table, id string) {
	t, err := mywant.ResourceTable(table)
	if err == nil {
		err = t.Delete(id)
	}
	if err != nil {
		log.Printf("[WARN] forgetting %s %s: %v", table, id, err)
	}
}

// loadKeptAgents registers the kept capabilities, then the kept agents.
func loadKeptAgents(reg *mywant.AgentRegistry) {
	if t, err := mywant.ResourceTable("capabilities"); err == nil {
		_ = t.Each(func(id string, data []byte) error {
			var c mywant.Capability
			if err := json.Unmarshal(data, &c); err != nil || c.Name == "" {
				log.Printf("[WARN] kept capability %s: %v", id, err)
				return nil
			}
			reg.RegisterCapability(c)
			return nil
		})
	}
	if t, err := mywant.ResourceTable("agents"); err == nil {
		_ = t.Each(func(id string, data []byte) error {
			var d keptAgentDoc
			if err := json.Unmarshal(data, &d); err != nil || d.Name == "" {
				log.Printf("[WARN] kept agent %s: %v", id, err)
				return nil
			}
			reg.RegisterAgent(newDataAgent(d.Name, d.Type, d.Capabilities, d.Labels))
			return nil
		})
	}
}
