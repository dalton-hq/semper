// Renders a component inside a throwaway router, so Links work in tests.
import type { ReactNode } from "react";
import { render, screen } from "@testing-library/react";
import { RouterProvider, createMemoryHistory, createRootRoute, createRouter } from "@tanstack/react-router";

export async function renderInRouter(ui: ReactNode) {
  const rootRoute = createRootRoute({ component: () => <div data-testid="routed">{ui}</div> });
  const router = createRouter({ routeTree: rootRoute, history: createMemoryHistory({ initialEntries: ["/"] }) });
  const result = render(<RouterProvider router={router} />);
  await screen.findByTestId("routed");
  return { ...result, router };
}
