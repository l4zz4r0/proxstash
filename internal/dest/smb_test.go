package dest

import (
	"testing"

	"proxstash/internal/model"
)

func TestNormalizeSMB(t *testing.T) {
	want := model.Dest{Address: "nas", Share: "backup", Path: "a/b", User: "u"}
	for _, d := range []model.Dest{
		{Address: "nas", Share: "backup", Path: "a/b", User: "u"},
		{Address: `\\nas\backup\a\b`, User: "u"},
		{Address: "smb://nas/backup/a/b/", User: "u"},
		{Address: "//nas", Share: `backup\a`, Path: "/b/", User: "u"},
	} {
		if err := NormalizeSMB(&d); err != nil || d != want {
			t.Errorf("%+v, %v", d, err)
		}
	}
	d := model.Dest{Address: "nas", Share: "s", User: `CASA\ugo`}
	if NormalizeSMB(&d) != nil || d.Domain != "CASA" || d.User != "ugo" {
		t.Errorf("%+v", d)
	}
	for _, d := range []model.Dest{{Share: "s", User: "u"}, {Address: "nas", User: "u"}, {Address: "nas", Share: "s"}, {Address: "nas", Share: "s", Path: "../x", User: "u"}} {
		if NormalizeSMB(&d) == nil {
			t.Errorf("%+v accepted", d)
		}
	}
}
