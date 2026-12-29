def vulnerabilities: [.Results[].Vulnerabilities[]?];
def high_or_critical: .Severity == "HIGH" or .Severity == "CRITICAL";
def has_fix: (.FixedVersion // "") != "";

def fixable_gate_findings:
  vulnerabilities | map(select(high_or_critical and has_fix));

def vulnerability_counts:
  fixable_gate_findings as $violations |
  {
    fixable_critical: ($violations | map(select(.Severity == "CRITICAL")) | length),
    fixable_high: ($violations | map(select(.Severity == "HIGH")) | length),
    unfixed_high_critical: (vulnerabilities | map(select(high_or_critical and (has_fix | not))) | length)
  };

def unfixed_report:
  .Results |= map(.Vulnerabilities |= ((. // []) | map(select(has_fix | not)))
    | select(.Vulnerabilities | length > 0));
