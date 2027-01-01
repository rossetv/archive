package api

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// golden maps each testdata file to a fresh value of the struct it must fit.
var golden = map[string]func() any{
	"error.json":                             func() any { return new(Error) },
	"me.json":                                func() any { return new(MeResponse) },
	"sessions.json":                          func() any { return new(SessionsResponse) },
	"documents.json":                         func() any { return new(DocumentsResponse) },
	"ids.json":                               func() any { return new(IDsResponse) },
	"search_read.json":                       func() any { return new(SearchReadResponse) },
	"search_close.json":                      func() any { return new(SearchCloseResponse) },
	"search_close_request.json":              func() any { return new(SearchCloseRequest) },
	"facets.json":                            func() any { return new(FacetsResponse) },
	"arrivals.json":                          func() any { return new(ArrivalsResponse) },
	"desk.json":                              func() any { return new(DeskResponse) },
	"piles.json":                             func() any { return new(PilesResponse) },
	"upload.json":                            func() any { return new(UploadResponse) },
	"unlock_request.json":                    func() any { return new(UnlockRequest) },
	"unlock.json":                            func() any { return new(UnlockResponse) },
	"pdf_passwords.json":                     func() any { return new(PDFPasswordsResponse) },
	"values.json":                            func() any { return new(ValuesResponse) },
	"document.json":                          func() any { return new(DocumentResponse) },
	"document_text.json":                     func() any { return new(TextResponse) },
	"sizes.json":                             func() any { return new(SizesResponse) },
	"matches.json":                           func() any { return new(MatchesResponse) },
	"document_patch_request.json":            func() any { return new(PatchRequest) },
	"document_rerun_request.json":            func() any { return new(RerunRequest) },
	"bulk_request.json":                      func() any { return new(BulkRequest) },
	"bulk_rerun_request.json":                func() any { return new(BulkRequest) },
	"bulk.json":                              func() any { return new(BulkResponse) },
	"activity.json":                          func() any { return new(ActivityResponse) },
	"held_accept_request.json":               func() any { return new(AcceptHeldRequest) },
	"held_accept.json":                       func() any { return new(AcceptHeldResponse) },
	"held_allow.json":                        func() any { return new(AllowHeldResponse) },
	"held_files.json":                        func() any { return new(HeldFilesResponse) },
	"held_text.json":                         func() any { return new(HeldTextResponse) },
	"held_drop.json":                         func() any { return new(DropHeldResponse) },
	"review.json":                            func() any { return new(ReviewResponse) },
	"copy_answer_request.json":               func() any { return new(CopyAnswerRequest) },
	"copy_answer.json":                       func() any { return new(CopyAnswerResponse) },
	"kept_scan.json":                         func() any { return new(KeptScan) },
	"held_allow_request.json":                func() any { return new(AllowHeldRequest) },
	"trash.json":                             func() any { return new(TrashResponse) },
	"trash_empty.json":                       func() any { return new(EmptyTrashResponse) },
	"trash_empty_request.json":               func() any { return new(EmptyTrashRequest) },
	"passkey_link_info.json":                 func() any { return new(PasskeyLinkInfoResponse) },
	"setup_info.json":                        func() any { return new(SetupInfoResponse) },
	"setup_request.json":                     func() any { return new(SetupRequest) },
	"enrol.json":                             func() any { return new(EnrolResponse) },
	"enrol_totp.json":                        func() any { return new(EnrolResponse) },
	"invite_info.json":                       func() any { return new(InviteInfoResponse) },
	"invite_accept_request.json":             func() any { return new(InviteAcceptRequest) },
	"login_password_request.json":            func() any { return new(PasswordLoginRequest) },
	"login_code_request.json":                func() any { return new(CodeLoginRequest) },
	"invites_ended.json":                     func() any { return new(InvitesEndedResponse) },
	"password_change.json":                   func() any { return new(PasswordChangeResponse) },
	"password_change_request.json":           func() any { return new(PasswordChangeRequest) },
	"login.json":                             func() any { return new(LoginResponse) },
	"login_done.json":                        func() any { return new(LoginResponse) },
	"passkey_begin.json":                     func() any { return new(PasskeyBeginResponse) },
	"passkey_finish_request.json":            func() any { return new(PasskeyFinishRequest) },
	"stepup_begin_request.json":              func() any { return new(StepupBeginRequest) },
	"stepup.json":                            func() any { return new(StepupResponse) },
	"passkeys.json":                          func() any { return new(PasskeysResponse) },
	"totp_begin.json":                        func() any { return new(TOTPBeginResponse) },
	"totp_confirm_request.json":              func() any { return new(TOTPConfirmRequest) },
	"signin_settings.json":                   func() any { return new(SigninSettings) },
	"groups.json":                            func() any { return new(GroupsResponse) },
	"group_request.json":                     func() any { return new(GroupRequest) },
	"group.json":                             func() any { return new(Group) },
	"users.json":                             func() any { return new(UsersResponse) },
	"user_request.json":                      func() any { return new(UserRequest) },
	"user.json":                              func() any { return new(ManagedUser) },
	"invite_request.json":                    func() any { return new(InviteRequest) },
	"link.json":                              func() any { return new(LinkResponse) },
	"invites.json":                           func() any { return new(InvitesResponse) },
	"ai_settings.json":                       func() any { return new(AISettingsResponse) },
	"ai_settings_request.json":               func() any { return new(AISettingsRequest) },
	"ai_settings_keep_request.json":          func() any { return new(AISettingsRequest) },
	"ai_test_request.json":                   func() any { return new(AITestRequest) },
	"ai_try_request.json":                    func() any { return new(AITryRequest) },
	"test_result.json":                       func() any { return new(TestResult) },
	"ai_models.json":                         func() any { return new(ModelsResponse) },
	"rules.json":                             func() any { return new(RulesResponse) },
	"rules_request.json":                     func() any { return new(RulesRequest) },
	"rule_advice.json":                       func() any { return new(RuleAdviceResponse) },
	"rule_advice_one.json":                   func() any { return new(RuleAdvice) },
	"rule_advice_request.json":               func() any { return new(RuleAdviceRequest) },
	"rule_advice_refusal.json":               func() any { return new(RuleAdviceRefusal) },
	"rule_pair.json":                         func() any { return new(RulePair) },
	"rule_keep_both_request.json":            func() any { return new(RuleKeepBothRequest) },
	"rule_answer_request.json":               func() any { return new(RuleAnswerRequest) },
	"rule_answer.json":                       func() any { return new(RuleAnswerResponse) },
	"rule_answer_failed.json":                func() any { return new(RuleAnswerResponse) },
	"collections.json":                       func() any { return new(CollectionsResponse) },
	"collections_request.json":               func() any { return new(CollectionsRequest) },
	"collection_rules.json":                  func() any { return new(CollectionRulesResponse) },
	"collection_rules_request.json":          func() any { return new(CollectionRulesRequest) },
	"mail_settings.json":                     func() any { return new(MailSettingsResponse) },
	"mail_settings_request.json":             func() any { return new(MailSettingsRequest) },
	"confirmation_settings.json":             func() any { return new(ConfirmationSettingsResponse) },
	"confirmation_settings_request.json":     func() any { return new(ConfirmationSettingsRequest) },
	"taxonomy.json":                          func() any { return new(TaxonomyResponse) },
	"taxonomy_impact.json":                   func() any { return new(ImpactResponse) },
	"taxonomy_rename_request.json":           func() any { return new(RenameRequest) },
	"taxonomy_merge_request.json":            func() any { return new(MergeRequest) },
	"taxonomy_several.json":                  func() any { return new(ValuesRequest) },
	"taxonomy_merge_several.json":            func() any { return new(MergeValuesRequest) },
	"value.json":                             func() any { return new(Value) },
	"connector.json":                         func() any { return new(ConnectorResponse) },
	"my_claude.json":                         func() any { return new(MyClaudeResponse) },
	"connector_gateway.json":                 func() any { return new(ConnectorResponse) },
	"my_claude_gateway.json":                 func() any { return new(MyClaudeResponse) },
	"security_log.json":                      func() any { return new(SecurityLogResponse) },
	"proxy_settings.json":                    func() any { return new(ProxySettings) },
	"maintenance.json":                       func() any { return new(MaintenanceResponse) },
	"health.json":                            func() any { return new(HealthResponse) },
	"attributes.json":                        func() any { return new(AttributesResponse) },
	"letter.json":                            func() any { return new(LetterResponse) },
	"attribute_examples.json":                func() any { return new(ExamplesResponse) },
	"attribute.json":                         func() any { return new(SettingsAttribute) },
	"attribute_new_request.json":             func() any { return new(NewAttributeRequest) },
	"attribute_patch_request.json":           func() any { return new(AttributePatchRequest) },
	"attribute_impact.json":                  func() any { return new(AttributeImpact) },
	"attribute_merge_impact.json":            func() any { return new(AttributeMergeImpact) },
	"attribute_merge_request.json":           func() any { return new(AttributeMergeRequest) },
	"attribute_rule_request.json":            func() any { return new(AttributeRuleRequest) },
	"attribute_put_back_request.json":        func() any { return new(PutBackRequest) },
	"attribute_setup_request.json":           func() any { return new(AttributeSetupRequest) },
	"places.json":                            func() any { return new(PlacesResponse) },
	"value_id_request.json":                  func() any { return new(ValueIDRequest) },
	"value_id_refusal.json":                  func() any { return new(IDRefusal) },
	"changes_undo_request.json":              func() any { return new(UndoRequest) },
	"changes_undo_refusal.json":              func() any { return new(UndoRefusal) },
	"me_attributes.json":                     func() any { return new(MeResponse) },
	"document_attributes.json":               func() any { return new(DocumentResponse) },
	"document_patch_attributes_request.json": func() any { return new(PatchRequest) },
	"facets_attributes.json":                 func() any { return new(FacetsResponse) },
	"bulk_attribute_request.json":            func() any { return new(BulkRequest) },
	"value_account.json":                     func() any { return new(Value) },
	"attribute_origin.json":                  func() any { return new(SettingsAttribute) },
	"reprocess_estimate_request.json":        func() any { return new(EstimateRequest) },
	"reprocess_estimate.json":                func() any { return new(Estimate) },
	"reprocess_request.json":                 func() any { return new(ReprocessRequest) },
	"reprocess_estimate_refusal.json":        func() any { return new(EstimateRefusal) },
	"reprocess_runs.json":                    func() any { return new(RunsResponse) },
	"reprocess_rest_request.json":            func() any { return new(RestRequest) },
	"reprocess_changes.json":                 func() any { return new(ReprocessChanges) },
	"reprocess_undo.json":                    func() any { return new(UndoRunResponse) },
	"rules_add_request.json":                 func() any { return new(AddRuleRequest) },
	"rules_added.json":                       func() any { return new(RulesResponse) },
	"rule_offer.json":                        func() any { return new(RuleOfferResponse) },
	"rule_request.json":                      func() any { return new(RuleRequest) },
	"suggestion.json":                        func() any { return new(Suggestion) },
	"suggestion_failed.json":                 func() any { return new(Suggestion) },
}

func normalise(t *testing.T, b []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestGoldenFilesRoundTrip(t *testing.T) {
	for name, mk := range golden {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			raw, err := os.ReadFile(filepath.Join("testdata", name))
			if err != nil {
				t.Fatal(err)
			}
			dec := json.NewDecoder(bytes.NewReader(raw))
			dec.DisallowUnknownFields()
			v := mk()
			if err := dec.Decode(v); err != nil {
				t.Fatalf("decode: %v", err)
			}
			out, err := json.Marshal(v)
			if err != nil {
				t.Fatal(err)
			}
			want, got := normalise(t, raw), normalise(t, out)
			if !reflect.DeepEqual(want, got) {
				t.Errorf("round trip differs\nwant %s\ngot  %s", raw, out)
			}
		})
	}
}

func TestEveryGoldenFileIsRegistered(t *testing.T) {
	files, err := filepath.Glob("testdata/*.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if _, ok := golden[filepath.Base(f)]; !ok {
			t.Errorf("%s has no entry in the golden table", f)
		}
	}
	for name := range golden {
		if !slices.Contains(files, filepath.Join("testdata", name)) {
			t.Errorf("table lists %s, which does not exist", name)
		}
	}
}

// Every exported struct must be reachable from some golden body, so no shape
// ships without an example.
func TestEveryStructHasAGolden(t *testing.T) {
	reached := map[string]bool{}
	var walk func(reflect.Type)
	walk = func(rt reflect.Type) {
		switch rt.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
			walk(rt.Elem())
		case reflect.Struct:
			if reached[rt.Name()] {
				return
			}
			reached[rt.Name()] = true
			for f := range rt.Fields() {
				walk(f.Type)
			}
		}
	}
	for _, mk := range golden {
		walk(reflect.TypeOf(mk()))
	}

	fset := token.NewFileSet()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, s := range gd.Specs {
				ts, ok := s.(*ast.TypeSpec)
				if !ok {
					continue
				}
				if _, isStruct := ts.Type.(*ast.StructType); isStruct && ts.Name.IsExported() && !reached[ts.Name.Name] {
					t.Errorf("struct %s appears in no golden file", ts.Name.Name)
				}
			}
		}
	}
}

func TestSecretUpdateKeepsRemoveReplaceApart(t *testing.T) {
	var r AISettingsRequest
	if err := json.Unmarshal([]byte(`{"anthropic_key":null,"openai_key":"k"}`), &r); err != nil {
		t.Fatal(err)
	}
	if !r.AnthropicKey.Present || r.AnthropicKey.Value != nil {
		t.Errorf("null should mean remove, got %+v", r.AnthropicKey)
	}
	if !r.OpenAIKey.Present || r.OpenAIKey.Value == nil || *r.OpenAIKey.Value != "k" {
		t.Errorf("string should mean replace, got %+v", r.OpenAIKey)
	}
	var keep AISettingsRequest
	if err := json.Unmarshal([]byte(`{}`), &keep); err != nil {
		t.Fatal(err)
	}
	if keep.AnthropicKey.Present {
		t.Error("absent should mean keep")
	}
}
