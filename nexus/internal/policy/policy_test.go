package policy

import (
	"testing"
)

func TestNewEngine(t *testing.T) {
	e := NewEngine()
	if e == nil {
		t.Fatal("expected non-nil")
	}
}

func TestAddAndEvaluatePolicy(t *testing.T) {
	e := NewEngine()
	e.AddPolicy(&Policy{
		ID:      "test-1",
		Label:   "Test Allow All",
		Effect:  EffectAllow,
		Enabled: true,
		Conditions: []Condition{
			{Field: "env", Operator: "==", Value: "prod"},
		},
	})

	ctx := EvaluationContext{
		Action: "place",
		Data:   map[string]interface{}{"env": "prod"},
	}
	results := e.Evaluate(ctx)
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].PolicyID != "test-1" {
		t.Errorf("expected PolicyID test-1, got %s", results[0].PolicyID)
	}
	if results[0].Effect != EffectAllow {
		t.Errorf("expected Effect allow, got %s", results[0].Effect)
	}
}

func TestEvaluateNoMatch(t *testing.T) {
	e := NewEngine()
	e.AddPolicy(&Policy{
		ID:      "p1",
		Enabled: true,
		Conditions: []Condition{
			{Field: "region", Operator: "==", Value: "eu"},
		},
	})

	ctx := EvaluationContext{Data: map[string]interface{}{"region": "us"}}
	results := e.Evaluate(ctx)
	if len(results) != 0 {
		t.Errorf("expected 0 results for non-matching data, got %d", len(results))
	}
}

func TestEvaluateDisabledPolicy(t *testing.T) {
	e := NewEngine()
	e.AddPolicy(&Policy{
		ID:      "disabled-1",
		Enabled: false,
		Conditions: []Condition{
			{Field: "env", Operator: "==", Value: "prod"},
		},
	})

	ctx := EvaluationContext{Data: map[string]interface{}{"env": "prod"}}
	results := e.Evaluate(ctx)
	if len(results) != 0 {
		t.Errorf("expected 0 results for disabled policy, got %d", len(results))
	}
}

func TestCheckPlacementDeny(t *testing.T) {
	e := NewEngine()
	e.AddPolicy(&Policy{
		ID:       "deny-prod-t",
		Label:    "No Burstable",
		Effect:   EffectDeny,
		Severity: SeverityMandatory,
		Enabled:  true,
		Conditions: []Condition{
			{Field: "workload.tier", Operator: "==", Value: "production"},
			{Field: "node.instance_type", Operator: "contains", Value: "t"},
		},
	})

	allowed, reason := e.CheckPlacement("w-1", "node-1", map[string]interface{}{
		"workload.tier":  "production",
		"node.instance_type": "t3.medium",
	})
	if allowed {
		t.Error("expected denied for t3 instance on production")
	}
	if reason == "" {
		t.Error("expected non-empty reason")
	}
}

func TestCheckPlacementAllow(t *testing.T) {
	e := NewEngine()
	e.AddPolicy(&Policy{
		ID:       "deny-prod-t",
		Label:    "No Burstable",
		Effect:   EffectDeny,
		Severity: SeverityMandatory,
		Enabled:  true,
		Conditions: []Condition{
			{Field: "workload.tier", Operator: "==", Value: "production"},
			{Field: "node.instance_type", Operator: "contains", Value: "t"},
		},
	})

	allowed, _ := e.CheckPlacement("w-1", "node-1", map[string]interface{}{
		"workload.tier":  "staging",
		"node.instance_type": "m5.large",
	})
	if !allowed {
		t.Error("expected allowed for non-production tier on m5")
	}
}

func TestRemovePolicy(t *testing.T) {
	e := NewEngine()
	e.AddPolicy(&Policy{ID: "r1", Enabled: true})
	if len(e.ListPolicies()) != 1 {
		t.Fatal("expected 1 policy")
	}
	e.RemovePolicy("r1")
	if len(e.ListPolicies()) != 0 {
		t.Error("expected 0 policies after remove")
	}
}

func TestDefaultPolicies(t *testing.T) {
	policies := DefaultPolicies()
	if len(policies) == 0 {
		t.Fatal("expected at least 1 default policy")
	}
	names := make(map[string]bool)
	for _, p := range policies {
		if names[p.ID] {
			t.Errorf("duplicate policy ID: %s", p.ID)
		}
		names[p.ID] = true
		if p.ID == "" {
			t.Error("policy with empty ID")
		}
	}
}

func TestConditionOperators(t *testing.T) {
	e := NewEngine()

	tests := []struct {
		name     string
		cond     Condition
		data     map[string]interface{}
		expected bool
	}{
		{"eq match", Condition{Field: "a", Operator: "==", Value: "x"}, map[string]interface{}{"a": "x"}, true},
		{"eq no match", Condition{Field: "a", Operator: "==", Value: "x"}, map[string]interface{}{"a": "y"}, false},
		{"neq match", Condition{Field: "a", Operator: "!=", Value: "x"}, map[string]interface{}{"a": "y"}, true},
		{"gt", Condition{Field: "n", Operator: ">", Value: 5.0}, map[string]interface{}{"n": 10.0}, true},
		{"gt false", Condition{Field: "n", Operator: ">", Value: 5.0}, map[string]interface{}{"n": 3.0}, false},
		{"gte", Condition{Field: "n", Operator: ">=", Value: 5.0}, map[string]interface{}{"n": 5.0}, true},
		{"lt", Condition{Field: "n", Operator: "<", Value: 5.0}, map[string]interface{}{"n": 3.0}, true},
		{"lte", Condition{Field: "n", Operator: "<=", Value: 5.0}, map[string]interface{}{"n": 5.0}, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e.AddPolicy(&Policy{
				ID:      tt.name,
				Enabled: true,
				Conditions: []Condition{tt.cond},
			})
			results := e.Evaluate(EvaluationContext{Data: tt.data})
			matched := len(results) > 0
			if matched != tt.expected {
				t.Errorf("%s: matched=%v, want %v", tt.name, matched, tt.expected)
			}
			e.RemovePolicy(tt.name)
		})
	}
}

func TestContainsOperator(t *testing.T) {
	e := NewEngine()
	e.AddPolicy(&Policy{
		ID:      "contains-test",
		Enabled: true,
		Conditions: []Condition{
			{Field: "instance", Operator: "contains", Value: "t3"},
		},
	})

	results := e.Evaluate(EvaluationContext{Data: map[string]interface{}{"instance": "t3.large"}})
	if len(results) != 1 {
		t.Error("expected contains match")
	}

	results = e.Evaluate(EvaluationContext{Data: map[string]interface{}{"instance": "m5.large"}})
	if len(results) != 0 {
		t.Error("expected no contains match")
	}
}

func TestInOperator(t *testing.T) {
	e := NewEngine()
	e.AddPolicy(&Policy{
		ID:      "in-test",
		Enabled: true,
		Conditions: []Condition{
			{Field: "region", Operator: "in", Value: []interface{}{"eu-west-1", "eu-central-1"}},
		},
	})

	results := e.Evaluate(EvaluationContext{Data: map[string]interface{}{"region": "eu-west-1"}})
	if len(results) != 1 {
		t.Error("expected in match for eu-west-1")
	}

	results = e.Evaluate(EvaluationContext{Data: map[string]interface{}{"region": "us-east-1"}})
	if len(results) != 0 {
		t.Error("expected no in match for us-east-1")
	}
}
