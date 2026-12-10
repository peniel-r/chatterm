package provider

import "testing"

func TestKeySplitRoundTrip(t *testing.T) {
	// WhatsApp JIDs with a device part contain ':' themselves: only the first one separates.
	for _, native := range []string{"491701234567@s.whatsapp.net", "491701234567:12@s.whatsapp.net", ""} {
		id, got, ok := Split(Key("wa", native))
		if !ok || id != "wa" || got != native {
			t.Errorf("Split(Key(wa, %q)) = %q, %q, %v", native, id, got, ok)
		}
	}
	if _, _, ok := Split("491701234567@s.whatsapp.net"); ok {
		t.Error("a legacy key without prefix must not parse as namespaced")
	}
}

type fake struct {
	Provider
	id string
}

func (f fake) ID() string { return f.id }

func TestRegistryRouting(t *testing.T) {
	r := NewRegistry()
	r.Register(fake{id: "wa"})
	r.Register(fake{id: "discord"})

	p, native, err := r.ForChat("discord:123:456")
	if err != nil || p.ID() != "discord" || native != "123:456" {
		t.Fatalf("ForChat = %v, %q, %v", p, native, err)
	}
	if _, _, err := r.ForChat("teams:x"); err == nil {
		t.Error("unknown provider must be an error")
	}
	if _, _, err := r.ForChat("noprefix"); err == nil {
		t.Error("key without prefix must be an error")
	}
	if all := r.All(); len(all) != 2 || all[0].ID() != "wa" || all[1].ID() != "discord" {
		t.Errorf("All must keep registration order, got %v", all)
	}
}
