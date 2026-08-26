package lobby

import (
	"context"
	"testing"
)

func TestSeatedAnywhereFindsAPlayerHoldingASeat(t *testing.T) {
	scheduler := NewScheduler()
	t.Cleanup(scheduler.Stop)
	registry := NewRegistry(scheduler, nil, quiet())
	t.Cleanup(registry.Shutdown)

	host := Player{ID: "host", Name: "Host", IsGuest: true}
	made, err := registry.Create(testConfig("race", 2), host)
	if err != nil {
		t.Fatalf("create lobby: %v", err)
	}
	ctx := context.Background()

	if !registry.SeatedAnywhere(ctx, host.ID) {
		t.Error("the host is sitting in a lobby but was reported as free")
	}
	if registry.SeatedAnywhere(ctx, "somebody-else") {
		t.Error("a player who never joined was reported as seated")
	}
	if registry.SeatedAnywhere(ctx, "") {
		t.Error("an empty player id was reported as seated")
	}

	if err := made.Leave(ctx, host.ID, "left"); err != nil {
		t.Fatalf("leave: %v", err)
	}
	if registry.SeatedAnywhere(ctx, host.ID) {
		t.Error("a player who left is still reported as seated")
	}
}
