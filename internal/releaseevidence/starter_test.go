package releaseevidence

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNewStarterRequiresReleaseInputs(t *testing.T) {
	for name, change := range map[string]func(*AdoptionPilotRecord){
		"missing asset":       func(p *AdoptionPilotRecord) { p.Candidate.AssetFingerprint = "" },
		"identifier too long": func(p *AdoptionPilotRecord) { p.Participant.Identifier = strings.Repeat("x", 129) },
		"wrong asset":         func(p *AdoptionPilotRecord) { p.Candidate.AssetFingerprint = strings.Repeat("3", 64) },
		"suffix only":         func(p *AdoptionPilotRecord) { p.Execution.GuideRef = "@v" + p.Candidate.Version },
		"repeated suffix":     func(p *AdoptionPilotRecord) { p.Execution.GuideRef += "@v" + p.Candidate.Version },
		"unrelated guide":     func(p *AdoptionPilotRecord) { p.Execution.GuideRef = "other.md@v" + p.Candidate.Version },
		"empty scenario":      func(p *AdoptionPilotRecord) { p.Execution.Scenario = " \t" },
		"empty criterion":     func(p *AdoptionPilotRecord) { p.AcceptancePredicate = " " },
		"empty outcome":       func(p *AdoptionPilotRecord) { p.Result.Summary = "\n" },
		"empty cleanup":       func(p *AdoptionPilotRecord) { p.Cleanup.Details = " " },
		"blank friction": func(p *AdoptionPilotRecord) {
			p.UnresolvedFriction = []AdoptionPilotFriction{{Severity: "high", Summary: " "}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			head, before, index := writeAttachIndex(t, dir, true)
			p := validAdoptionPilot(index.Candidate, "starter", false)
			change(&p)
			next := filepath.Join(dir, "index-r1.json")
			_, err := AttachGate(GateAttachOptions{IndexPath: head, Gate: "adoption_pilot_1",
				EvidenceFile: writePilotRecord(t, dir, "starter.json", p),
				EvidenceRef:  "urn:example:starter", Output: next})
			if err == nil {
				t.Fatal("unbound pilot recorded as a passed starter")
			}
			assertFileBytes(t, head, before)
			assertNotExist(t, next)
		})
	}
}

func TestNewStarterRequiresExplicitFriction(t *testing.T) {
	idx := openIndex(RecordStatusActive)
	p := validAdoptionPilot(idx.Candidate, "starter", false)
	var obj map[string]any
	if err := json.Unmarshal(marshalRecord(t, p, true), &obj); err != nil {
		t.Fatal(err)
	}
	delete(obj, "unresolved_friction")
	b := marshalRecord(t, obj, true)
	header, err := inspectArtifactHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	const gate = "adoption_pilot_1"
	if _, err := adaptGateRecord(b, header, idx, gate); err == nil {
		t.Fatal("omitted friction accepted as no friction")
	}
	if _, err := replayGateRecord(b, header, idx, gate, BoundStarterAdapter); err == nil {
		t.Fatal("omitted friction credited on replay")
	}
}

// Recreate a chain that already contained an independent review when
// starter records still had only version, commit and pack identity.
func TestLegacyStartersReplayWithoutQualifyingReview(t *testing.T) {
	f, _ := fullClosureFixture(t, false)
	root := f.bundle(t)
	saved := readBundleTestInventory(t, root)
	digests := make(map[string]string)
	for _, gate := range []string{"adoption_pilot_1", "adoption_pilot_2"} {
		file := f.gateFiles[gate]
		var obj map[string]any
		if err := json.Unmarshal(mustRead(t, file), &obj); err != nil {
			t.Fatal(err)
		}
		delete(obj["candidate"].(map[string]any), "asset_fingerprint")
		delete(obj, "unresolved_friction")
		content := marshalRecord(t, obj, true)
		digests[gate] = independentClosureDigest(content)
		if err := os.WriteFile(file, content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	independentClosureRewriteIndexes(t, root, func(i *Index) {
		for name, digest := range digests {
			gate, err := gatePointer(&i.Gates, name)
			if err != nil {
				t.Fatal(err)
			}
			if gate.Evidence != nil {
				gate.Evidence.Record.Adapter = AdoptionPilotAdapter
				gate.Evidence.Digest = digest
			}
		}
	})
	// The test helper normally writes a current outcome, not the one
	// recorded by the old CLI.
	inventory := readBundleTestInventory(t, root)
	inventory.Outcome = saved.Outcome
	if inventory.Outcome.ReadinessDecision != DecisionGo {
		t.Fatal("need a complete historical chain")
	}
	writeBundleTestInventory(t, root, inventory)
	result := independentClosureAssertValid(t, root, f.records, 14, 16).Bundle.IndexVerification
	want := []string{"adoption_pilot_1", "adoption_pilot_2", "independent_authoring_reproduction"}
	if !sortStringsEqual(result.OpenGates, want) || result.ReadinessDecision != DecisionNoGo {
		t.Fatalf("historical pass credited: %+v", result)
	}
	head := readBundleTestIndex(t, filepath.Join(root, inventory.HeadIndex))
	for _, gate := range want {
		if _, err := verifyRemoteObjectRecord(head, gate, mustRead(t, f.gateFiles[gate])); err != nil {
			t.Fatalf("%s: %v", gate, err)
		}
	}
	// Changing only the adapter label must not upgrade either original.
	head.Gates.AdoptionPilot1.Evidence.Record.Adapter = BoundStarterAdapter
	if _, err := verifyRemoteObjectRecord(head, want[0], mustRead(t, f.gateFiles[want[0]])); err == nil {
		t.Fatal("missing starter inputs accepted as bound")
	}
	independentClosureRewriteIndexes(t, root, func(i *Index) {
		for _, gate := range []Gate{i.Gates.AdoptionPilot1, i.Gates.AdoptionPilot2} {
			if gate.Evidence != nil {
				gate.Evidence.Record.Adapter = BoundStarterAdapter
			}
		}
	})
	independentClosureRejectMetadataLie(t, root, f.records)
}

func TestReviewUsesSameStarterRulesWhenReplayed(t *testing.T) {
	idx := openIndex(RecordStatusActive)
	idx.Gates.AdoptionPilot1 = Gate{Status: GateStatusPassed, Evidence: pilotEvidence("author", BoundStarterAdapter)}
	idx.Gates.AdoptionPilot2 = Gate{Status: GateStatusPassed, Evidence: pilotEvidence("reader", BoundStarterAdapter)}
	r := validReviewedPilot(idx.Candidate, "author", "reader")
	r.Execution.Scenario = " "
	b := marshalRecord(t, r, true)
	header, err := inspectArtifactHeader(b)
	if err != nil {
		t.Fatal(err)
	}
	const gate = "independent_authoring_reproduction"
	if _, err := adaptGateRecord(b, header, idx, gate); err == nil {
		t.Fatal("empty scenario accepted by writer")
	}
	if _, err := replayGateRecord(b, header, idx, gate, IndependentAuthoringPilotAdapterV2); err == nil {
		t.Fatal("empty scenario accepted on replay")
	}
	idx.Gates.AdoptionPilot1.Evidence.Record.Adapter = AdoptionPilotAdapter
	r.Execution.Scenario = "review/backfill"
	if _, err := pilotAttachment(r, idx, gate); err == nil {
		t.Fatal("new review accepted against legacy starter")
	}
}
