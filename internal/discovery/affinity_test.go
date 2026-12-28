package discovery

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestNodeSelector(t *testing.T) {
	node := &corev1.Node{ObjectMeta: metav1.ObjectMeta{
		Name: "worker-1",
		Labels: map[string]string{
			corev1.LabelHostname:        "worker-physical",
			"storage.example.com/rack":  "rack-1",
			"storage.example.com/slots": "10",
		},
	}}
	rack := corev1.NodeSelectorRequirement{Key: "storage.example.com/rack", Operator: corev1.NodeSelectorOpIn, Values: []string{"rack-1"}}
	field := corev1.NodeSelectorRequirement{Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpIn, Values: []string{node.Name}}
	expr := func(requirements ...corev1.NodeSelectorRequirement) corev1.NodeSelectorTerm {
		return corev1.NodeSelectorTerm{MatchExpressions: requirements}
	}
	fieldExpr := func(requirements ...corev1.NodeSelectorRequirement) corev1.NodeSelectorTerm {
		return corev1.NodeSelectorTerm{MatchFields: requirements}
	}
	for _, tt := range []struct {
		name    string
		terms   []corev1.NodeSelectorTerm
		match   bool
		invalid bool
	}{
		{name: "no terms", invalid: true},
		{name: "empty term", terms: []corev1.NodeSelectorTerm{{}}},
		{name: "hostname in list", terms: []corev1.NodeSelectorTerm{hostnameSelector("other", "worker-physical")}, match: true},
		{name: "node name differs from hostname", terms: []corev1.NodeSelectorTerm{hostnameSelector(node.Name)}},
		{name: "AND of expressions and fields", terms: []corev1.NodeSelectorTerm{{
			MatchExpressions: []corev1.NodeSelectorRequirement{rack, {Key: corev1.LabelHostname, Operator: corev1.NodeSelectorOpExists}},
			MatchFields:      []corev1.NodeSelectorRequirement{field},
		}}, match: true},
		{name: "one failed expression rejects term", terms: []corev1.NodeSelectorTerm{expr(rack, hostnameSelector("other").MatchExpressions[0])}},
		{name: "one failed field rejects term", terms: []corev1.NodeSelectorTerm{{
			MatchExpressions: []corev1.NodeSelectorRequirement{rack},
			MatchFields:      []corev1.NodeSelectorRequirement{field, {Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpNotIn, Values: []string{node.Name}}},
		}}},
		{name: "OR of terms", terms: []corev1.NodeSelectorTerm{hostnameSelector("other"), {}, {MatchFields: []corev1.NodeSelectorRequirement{field}}}, match: true},
		{name: "field NotIn", terms: []corev1.NodeSelectorTerm{{
			MatchFields: []corev1.NodeSelectorRequirement{{Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpNotIn, Values: []string{"other"}}},
		}}, match: true},
		{name: "label NotIn including absent label", terms: []corev1.NodeSelectorTerm{expr(
			corev1.NodeSelectorRequirement{Key: rack.Key, Operator: corev1.NodeSelectorOpNotIn, Values: []string{"rack-2"}},
			corev1.NodeSelectorRequirement{Key: "missing", Operator: corev1.NodeSelectorOpNotIn, Values: []string{"foo"}},
		)}, match: true},
		{name: "Exists without label", terms: []corev1.NodeSelectorTerm{expr(corev1.NodeSelectorRequirement{Key: "missing", Operator: corev1.NodeSelectorOpExists})}},
		{name: "DoesNotExist without label", terms: []corev1.NodeSelectorTerm{expr(corev1.NodeSelectorRequirement{Key: "missing", Operator: corev1.NodeSelectorOpDoesNotExist})}, match: true},
		{name: "numeric range", terms: []corev1.NodeSelectorTerm{expr(
			corev1.NodeSelectorRequirement{Key: "storage.example.com/slots", Operator: corev1.NodeSelectorOpGt, Values: []string{"9"}},
			corev1.NodeSelectorRequirement{Key: "storage.example.com/slots", Operator: corev1.NodeSelectorOpLt, Values: []string{"11"}},
		)}, match: true},
		{name: "numeric label is nonnumeric", terms: []corev1.NodeSelectorTerm{expr(corev1.NodeSelectorRequirement{Key: rack.Key, Operator: corev1.NodeSelectorOpGt, Values: []string{"9"}})}},
		{name: "numeric selector is nonnumeric", terms: []corev1.NodeSelectorTerm{expr(corev1.NodeSelectorRequirement{Key: rack.Key, Operator: corev1.NodeSelectorOpLt, Values: []string{"nine"}})}, invalid: true},
		{name: "unknown operator invalidates whole selector", terms: []corev1.NodeSelectorTerm{expr(rack), expr(corev1.NodeSelectorRequirement{Key: rack.Key, Operator: "Equals", Values: []string{"rack-1"}})}, invalid: true},
		{name: "operator on field unsupported", invalid: true, terms: []corev1.NodeSelectorTerm{fieldExpr(
			corev1.NodeSelectorRequirement{Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpExists},
		)}},
		{name: "unknown field with NotIn cannot grant eligibility", invalid: true, terms: []corev1.NodeSelectorTerm{fieldExpr(
			corev1.NodeSelectorRequirement{Key: "spec.unschedulable", Operator: corev1.NodeSelectorOpNotIn, Values: []string{"other"}},
		)}},
		{name: "field requires exactly one value", invalid: true, terms: []corev1.NodeSelectorTerm{fieldExpr(
			corev1.NodeSelectorRequirement{Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpIn, Values: []string{node.Name, "other"}},
		)}},
		{name: "invalid field value", invalid: true, terms: []corev1.NodeSelectorTerm{fieldExpr(
			corev1.NodeSelectorRequirement{Key: metav1.ObjectNameField, Operator: corev1.NodeSelectorOpNotIn, Values: []string{"bad/name"}},
		)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			selector, err := parseNodeSelector(&corev1.NodeSelector{NodeSelectorTerms: tt.terms})
			if (err != nil) != tt.invalid {
				t.Fatalf("parseNodeSelector error = %v, want invalid selector %v", err, tt.invalid)
			}
			if err == nil && selector.matches(node) != tt.match {
				t.Errorf("matches(%q) = %v, want %v", node.Name, !tt.match, tt.match)
			}
		})
	}
}
