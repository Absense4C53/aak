package config

import (
	"strings"
	"testing"
)

func checkSelection(t *testing.T, p *Project, q TestSelection, want string) {
	t.Helper()
	got, err := p.SelectTests(q)
	if err != nil {
		t.Fatal(q, err)
	}
	var keys []string
	for _, v := range got {
		c := v.Configuration
		if c.DesignName != v.Test.Design {
			t.Fatal(v)
		}
		keys = append(keys, c.DesignName+":"+c.ProfileName+":"+v.ID)
	}
	if strings.Join(keys, ",") != want {
		t.Errorf("%+v: %v, want %s", q, keys, want)
	}
}

func rejectSelection(t *testing.T, p *Project, q TestSelection, reason string) {
	t.Helper()
	if got, err := p.SelectTests(q); got != nil || err == nil || !strings.Contains(err.Error(), reason) {
		t.Errorf("%+v: got %v, %v, want %s", q, got, err, reason)
	}
}

func TestTestSets(t *testing.T) {
	p := catalog(t, `default_design="b"
[profiles.fast]
[designs.b]
[designs.a]
profiles=["fast","default"]
default_profile="fast"
[tests."a/id"]
design="b"
source="x.act"
[tests.zz]
design="a"
profile="default"
source="z.act"
[tests.y]
design="a"
source="y.act"
[tests.x]
design="a"
source="x.act"`)
	checkSelection(t, p, TestSelection{}, "b:default:a/id")
	checkSelection(t, p, TestSelection{ID: "x"}, "a:fast:x")
	checkSelection(t, p, TestSelection{Design: "a"}, "a:default:zz,a:fast:x,a:fast:y")
	checkSelection(t, p, TestSelection{Design: "a", Profile: "fast"}, "a:fast:x,a:fast:y")
	checkSelection(t, p, TestSelection{Design: "a", Profile: "default"}, "a:default:x,a:default:y,a:default:zz")
	checkSelection(t, p, TestSelection{All: true}, "a:default:zz,a:fast:x,a:fast:y,b:default:a/id")
	for _, q := range []TestSelection{{All: true, Design: "a"}, {All: true, Profile: "fast"}, {All: true, ID: "x"}, {All: true, Model: "prs"}, {ID: "zz", Profile: "fast"}, {ID: "x", Design: "b"}} {
		rejectSelection(t, p, q, "conflicts")
	}
	rejectSelection(t, p, TestSelection{ID: "X"}, "unknown test")
	rejectSelection(t, p, TestSelection{Design: "unknown"}, "design")
	rejectSelection(t, p, TestSelection{Profile: "fast"}, "disabled profile")
	rejectSelection(t, catalog(t, ""), TestSelection{All: true}, "no matching")
	p.DefaultDesign = ""
	rejectSelection(t, p, TestSelection{}, "ambiguous design")
	checkSelection(t, p, TestSelection{ID: "a/id"}, "b:default:a/id")
}

func TestWholeSelectionRequiresResolvedProfiles(t *testing.T) {
	p := catalog(t, `[profiles.fast]
[designs.cpu]
profiles=["fast","default"]
[tests.a]
source="a.act"
profile="fast"
[tests.b]
source="b.act"`)
	checkSelection(t, p, TestSelection{ID: "a"}, "cpu:fast:a")
	rejectSelection(t, p, TestSelection{All: true}, "ambiguous profile")
	rejectSelection(t, p, TestSelection{}, "ambiguous profile")
	delete(p.Tests, "b")
	checkSelection(t, p, TestSelection{All: true}, "cpu:fast:a")
	rejectSelection(t, p, TestSelection{Profile: "default"}, "no matching")
}

func TestSimulationChoice(t *testing.T) {
	p := catalog(t, `[profiles.fast]
[designs.cpu]
profiles=["default","fast"]
default_profile="default"
sim_test="pin"
prs_test="b_prs_test"
[tests.pin]
profile="fast"
source="pin.act"`, "tests/a_test.act", "tests/a_prs_test.act", "tests/b_prs_test.act")
	chp, prs := TestSelection{Model: "chp"}, TestSelection{Model: "prs"}
	checkSelection(t, p, chp, "cpu:fast:pin")
	checkSelection(t, p, prs, "cpu:default:b_prs_test")
	rejectSelection(t, p, TestSelection{Model: "chp", Profile: "default"}, "conflicts")
	d := p.Designs["cpu"]
	d.SimTest, d.PRSTest = "", ""
	p.Designs["cpu"] = d
	rejectSelection(t, p, chp, "ambiguous chp")
	rejectSelection(t, p, prs, "ambiguous prs")
	checkSelection(t, p, TestSelection{Model: "chp", Profile: "default"}, "cpu:default:a_test")
	delete(p.Tests, "a_prs_test")
	checkSelection(t, p, prs, "cpu:default:b_prs_test")
	delete(p.Tests, "b_prs_test")
	rejectSelection(t, p, prs, "no matching")
}
