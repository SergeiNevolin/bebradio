package ws

import "testing"

// frontendReactions must match REACTIONS in
// frontend/src/components/room/Reactions.tsx. The two sides drifted apart
// once when the emoji literals here were re-encoded from UTF-8 to CP1251
// mojibake, which made every reaction fail validation and silently vanish.
func TestReactionEmojisMatchFrontend(t *testing.T) {
	frontendReactions := []string{"❤️", "🔥", "😂", "👍", "🎉", "😮", "🙌", "💃"}

	if len(reactionEmojis) != len(frontendReactions) {
		t.Fatalf("reactionEmojis has %d entries, frontend sends %d", len(reactionEmojis), len(frontendReactions))
	}
	for _, emoji := range frontendReactions {
		if !reactionEmojis[emoji] {
			t.Errorf("frontend reaction %q is rejected by the backend allowlist", emoji)
		}
	}
}
