package main

import "testing"

func TestForkBody(t *testing.T) {
	b, err := forkBody("482", 482, "", "feature-x", "", "3d")
	if err != nil || b["task"] != "482" || b["pr"] != 482 || b["branch"] != "feature-x" || b["data"] != "anonymized" || b["expires"] != "3d" {
		t.Errorf("%v %v", b, err)
	}
	if _, ok := b["repo"]; ok {
		t.Error("repo sent though not given")
	}
	if b, _ := forkBody("", 0, "", "", "empty", ""); b["data"] != "empty" || len(b) != 1 {
		t.Errorf("%v", b)
	}
	if _, err := forkBody("", 0, "", "", "everything", ""); err == nil {
		t.Error("an unknown --data passed")
	}
}

func TestBudget(t *testing.T) {
	if b, err := budgetValue("off"); b != nil || err != nil {
		t.Errorf("off: %v %v", b, err)
	}
	if b, err := budgetValue("7.5€"); err != nil || *b != 7.5 {
		t.Errorf("7.5: %v %v", b, err)
	}
	if _, err := budgetValue("-3"); err == nil {
		t.Error("a negative budget passed")
	}
	c := int64(2000)
	if got := budgetText(agentKey{BudgetCents: &c, SpentCents: 400}); got != "4.00 € of 20 € spent this month" {
		t.Errorf("%q", got)
	}
}
