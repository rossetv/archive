package ses

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The template makes things in someone else's AWS account.
func TestTemplateMakesNoKeyAndGivesTheUserThreeActions(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("../../web/static/archive-inbox.yaml")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, no := range []string{"AWS::IAM::AccessKey", "ManagedPolicyArns", "Groups:", "NotAction", "AWS::IAM::Role", "AWS::IAM::Policy"} {
		if strings.Contains(text, no) {
			t.Errorf("holds %s", no)
		}
	}
	_, user, _ := strings.Cut(text, "Type: AWS::IAM::User")
	user, _, _ = strings.Cut(user, "\nOutputs:")
	var actions []string
	for _, line := range regexp.MustCompile(`Action:.*`).FindAllString(user, -1) {
		found := regexp.MustCompile(`[a-z0-9]+:[A-Za-z*]+|\*`).FindAllString(strings.TrimPrefix(line, "Action:"), -1)
		if len(found) == 0 {
			t.Errorf("actions not on their line: %q", line)
		}
		actions = append(actions, found...)
	}
	slices.Sort(actions)
	if !slices.Equal(actions, []string{"s3:DeleteObject", "s3:GetObject", "s3:ListBucket"}) {
		t.Errorf("the user may %v", actions)
	}
	for _, want := range []string{"ExpirationInDays: 30", "BlockPublicAcls: true", "BlockPublicPolicy: true", "IgnorePublicAcls: true", "RestrictPublicBuckets: true", "TlsPolicy: Require"} {
		if !regexp.MustCompile(`(?m)\b` + want + `$`).MatchString(text) {
			t.Errorf("lacks %s", want)
		}
	}
	unencrypted := regexp.MustCompile(`Effect: Deny\n +Principal: "\*"\n +Action: s3:\*\n +Resource: \[!GetAtt Bucket\.Arn, !Sub "\$\{Bucket\.Arn\}/\*"\]\n +Condition:\n +Bool: \{ "aws:SecureTransport": "false" \}\n`)
	if !unencrypted.MatchString(text) {
		t.Error("does not refuse unencrypted requests to the bucket")
	}
	_, params, _ := strings.Cut(text, "\nParameters:\n")
	params, _, _ = strings.Cut(params, "\nConditions:")
	var names []string
	for _, m := range regexp.MustCompile(`(?m)^  (\w+):$`).FindAllStringSubmatch(params, -1) {
		names = append(names, m[1])
	}
	if !slices.Equal(names, []string{"Address", "ExistingRuleSet"}) {
		t.Errorf("the template asks for %v", names)
	}
	for _, a := range regexp.MustCompile(`[A-Za-z0-9._-]+@[A-Za-z0-9-]+\.[A-Za-z0-9.-]*[A-Za-z]|\b[0-9]{1,3}(\.[0-9]{1,3}){3}\b`).FindAllString(text, -1) {
		if !strings.HasSuffix(a, "example.com") {
			t.Errorf("holds the address %s", a)
		}
	}
}
