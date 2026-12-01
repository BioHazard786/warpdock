import { QueryClient, QueryObserver } from "@tanstack/react-query";
import { describe, expect, it, vi } from "vitest";

import { reloadWorkspace } from "./workspace";

describe(reloadWorkspace, () => {
  it("pushes the new workspace's data to queries already on screen", async () => {
    const client = new QueryClient();
    let org = "one";
    const observer = new QueryObserver(client, {
      queryFn: () => org,
      queryKey: ["session"],
    });
    const unsubscribe = observer.subscribe(() => {});
    await observer.refetch();
    org = "two";
    await reloadWorkspace(client, async () => {});
    expect(observer.getCurrentResult().data).toBe("two");
    unsubscribe();
  });

  it("drops cached data of pages that are not on screen, after leaving the current one", async () => {
    const client = new QueryClient();
    client.setQueryData(["stacks"], ["from the old workspace"]);
    const goHome = vi.fn(async () => {});
    await reloadWorkspace(client, goHome);
    expect(goHome).toHaveBeenCalledOnce();
    expect(client.getQueryData(["stacks"])).toBeUndefined();
  });
});
