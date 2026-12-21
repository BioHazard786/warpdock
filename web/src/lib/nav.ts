import {
  IconBell,
  IconHistory,
  IconServer2,
  IconStack2,
  IconUsers,
} from "@tabler/icons-react";

import { can } from "@/lib/access";

// Shared by the sidebar and the command menu. `keys` is a G-prefixed sequence, e.g. G then S.
export const NAV = [
  {
    group: "Run",
    tint: "text-chart-1",
    items: [
      { icon: IconStack2, key: "S", label: "Stacks", to: "/" },
      {
        icon: IconServer2,
        key: "H",
        label: "Hosts",
        perm: "agent",
        to: "/agents",
      },
      {
        action: "logs",
        icon: IconBell,
        key: "A",
        label: "Alerts",
        perm: "stack",
        to: "/alerts",
      },
    ],
  },
  {
    group: "Workspace",
    tint: "text-chart-3",
    items: [
      {
        // Not for clients: they see their stacks, not who else is here.
        action: "logs",
        icon: IconUsers,
        key: "U",
        label: "Members",
        perm: "stack",
        to: "/members",
      },
      {
        icon: IconHistory,
        key: "L",
        label: "Audit log",
        perm: "audit",
        to: "/audit",
      },
    ],
  },
] as const;

export type NavItem = (typeof NAV)[number]["items"][number];

/** Groups with only the items this role may read; empty groups are dropped. */
export const visibleNav = (role: string | undefined, limited = false) =>
  NAV.map((g) => ({
    group: g.group,
    tint: g.tint,
    items: g.items.filter(
      (n) =>
        // The audit log is about the whole workspace.
        !(limited && "perm" in n && n.perm === "audit") &&
        (!("perm" in n) ||
          (role &&
            can(role, { [n.perm]: ["action" in n ? n.action : "read"] })))
    ),
  })).filter((g) => g.items.length > 0);
