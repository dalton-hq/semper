import { afterEach } from "vitest";
import { cleanup, configure } from "@testing-library/react";
import { clearAllCitations } from "../lib/citations";
import { clearDrafts } from "../lib/drafts";
import { clearAllDraftEdits } from "../lib/draftEdits";
import { clearFolds } from "../lib/folds";

// On a busy machine a page can take more than Testing Library's one second to
// draw. A test that passes is no slower; vite.config.ts gives each room for it.
configure({ asyncUtilTimeout: 5_000 });

// jsdom has no scrolling; the router restores scroll on navigation.
window.scrollTo = () => {};

// Vitest runs without globals, so Testing Library cannot clean up by itself.
afterEach(() => {
  cleanup();
  // Drafts live outside React, for the tab's life; each test starts with none.
  clearDrafts();
  clearAllCitations();
  clearAllDraftEdits();
  clearFolds();
});
