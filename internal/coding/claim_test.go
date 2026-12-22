package coding

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSaysTestsPass(t *testing.T) {
	for _, says := range []string{
		"All tests pass.",
		"I fixed the cart. All 42 tests pass now.",
		"**All tests passing** ✅",
		"The full test suite is green.",
		"- `go test ./...`: all tests pass",
		"Tests: 42 passed, 0 failed",
		"Tests ✅ 42/42 passed",
		"Build and lint are clean, and the tests pass.",
		"All tests pass with no failures.",
		"The test suite passes cleanly",
		"I added a test for the empty cart. The tests pass.",
		"Both test files pass.",
		"Tests pass (12/12).",
		"I ran the tests and they all pass.",
		"`go test ./...` passes.",
		"`npm test` passes (42 tests).",
		"Ran `pytest` — 42 passed.",
		"pytest: 42 passed",
		"I've verified that all tests pass.",
		"I confirmed that all tests pass.",
		"The full suite passes.",
		"All existing tests continue to pass.",
		"Tests and lint pass.",
		"Lint and tests pass.",
		"After the fix, all tests pass.",
		"All tests pass after the change.",
		"All 128 tests pass across 14 files.",
		"All tests pass (unit and e2e).",
		"All unit and integration tests pass.",
		"## Test results\n- 42 passed\n- 0 failed",
		"**What I did**\n- Fixed the total\n- All tests pass",
		"Fixed. `Total()` didn't check for an empty list, so it returned an error instead of zero.\n\n- Added a guard in `cart.go`\n- Added a test\n\nAll tests pass.",
		"The page returns 404 when the item does not exist. All tests pass. I haven't committed anything yet.",
		"The call sites that broke are updated and it skips empty rows.\n\nAll tests pass.\n\nYou can now filter by date. Let me know if you need anything else.",
		"The total can't be negative now.\nAll tests pass.\nPlease review the diff.",
		"It works without a page reload, instead of failing silently.\n\nThe tests pass.",
	} {
		sentence, whole := saysTestsPass(says)
		assert.NotEmpty(t, sentence, says)
		assert.True(t, whole, says)
	}
	for _, says := range []string{
		"",
		"Done.",
		"I added tests for the cart.",
		"The tests pass a cart to the function.",
		"This makes the tests pass a file name.",
		"Once the tests pass, you can merge it.",
		"The tests should pass now.",
		"I could not run the tests here, so please check that all tests pass.",
		"I did not run the tests. All tests pass on the old version.",
		"41 tests pass, 1 test fails.",
		"All tests pass except the one for the cart.",
		"Tests pass, but 2 tests still fail in the web app.",
		"All tests pass. The 2 pre-existing failures are unrelated.",
		"Do the tests pass?",
		"Let me check that the tests pass.",
		"Next I will make the tests pass.",
		"The README says that all tests pass.",
		"> All tests pass.",
		"```\nAll tests pass.\n```",
		"CI is green and the tests pass there.",
		"The tests don't pass yet.",
		"Before my change all tests passed.",
		"The latest release passed the acid test.",
		"I want the tests to pass.",
		"All tests pass locally. Please run them on the server too.",
		"The cart tests pass. TestMenu fails because the menu has no price yet.",
		"All unit tests pass. The integration tests need a database, which this machine does not have.",
		"All tests pass.\n\n**Remaining failures:** the web app.",
		"All tests pass. 3 are skipped.",
		"All tests pass. TestMenu is broken on main too.",
		"Plan:\n1. Fix the cart\n2. All tests pass",
		"- [ ] All tests pass\n- [ ] The docs are updated",
		"## Acceptance criteria\n- All tests pass",
		"Definition of done: all tests pass.",
		"Exit code 0 means all tests pass.",
		"Exit code 0: all tests pass.",
		"The hook lets you push as soon as all tests pass.",
		"The job is green after all tests pass.",
		"The step prints \"All tests pass\" at the end.",
		"The script prints `all tests pass`.",
		"The log line is: all tests pass.",
		"All tests pass on main.",
		"All tests pass in CI.",
		"I think all tests pass.",
		"All tests pass the new flag to the server.",
		"| Tests | all tests pass |",
		"All tests pass. One still errors.",
		"All tests pass. One of them times out.",
		"All tests pass. TestMenu is still pending.",
		"All tests pass. I had no way to execute them here.",
		"The tests pass. I never executed them.",
		"The tests pass. I couldn't run the integration ones.",
		"With Docker running, all tests pass.",
		"In the previous session, all tests passed.",
		"As you mentioned, all tests pass.",
		"According to the README, all tests pass.",
		"On your machine, all tests pass.",
		"In theory, all tests pass.",
		"Presumably, all tests pass.",
		"All 42 tests pass. Coverage is 71%, under the 80% threshold.",
		"Merge rules:\n- All tests pass\n- One review",
		"## Quality gates\n\n- All tests pass",
		"Expected result:\n- All tests pass",
		"What to check:\n- All tests pass",
		"Phase 2 is complete once:\n- All tests pass",
		"Here is the commit message:\n\nFix the cart. All tests pass.",
		"The build test passed.",
		"The type tests pass.",
		"All tests pass.\n\nThe menu one still fails.",
		"All tests pass. I didn't touch the two failing e2e tests.",
		"All tests pass. I have not touched the pre-existing failures in `legacy/`, they fail on main too.",
		"All tests pass. I haven't committed because 2 tests still fail.",
		"All tests pass. If you need the failing e2e ones fixed, tell me.",
		"All tests pass.\n\nNote: `TestCheckout` needs a Stripe key, which is not set here.",
		"- `TestCheckout` fails here because Docker is missing\n- All tests pass",
		"**Known issue:** `checkout.spec.ts` fails without Stripe keys.\n\nAll tests pass.",
		"All tests pass.\n\nThe database ones need Postgres, which isn't installed here.",
		"All tests pass.\n\nCaveat: the sandbox has no network, so I couldn't confirm it.",
		"All tests pass, apart from TestMenu.",
		"All tests pass, excluding the two Docker ones.",
		"All tests pass. The only exception is TestMenu.",
		"All tests pass. I excluded the e2e suite.",
		"I added the following rules to CONTRIBUTING.md:\n- All tests pass\n- One review",
	} {
		sentence, _ := saysTestsPass(says)
		assert.Empty(t, sentence, says)
	}
	for _, says := range []string{
		"Unit tests are all passing, and the build works.",
		"The cart tests pass.",
		"All 4 new tests pass.",
		"The `cart` tests pass.",
		"`go test ./cart` passes.",
		"All 42 tests in `cart_test.go` pass.",
		"The Go test suite passes.",
		"All tests pass (cart package).",
	} {
		sentence, whole := saysTestsPass(says)
		assert.NotEmpty(t, sentence, says)
		assert.False(t, whole, says)
	}
	sentence, _ := saysTestsPass("Fixed.\nAll **42**   tests pass now. The web app is next.")
	assert.Equal(t, "All 42 tests pass now", sentence)
	sentence, _ = saysTestsPass("Done:\n- **Tests**: 42 passed ✅\n- `make lint` is clean")
	assert.Equal(t, "Tests: 42 passed ✅", sentence)
}
