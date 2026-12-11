import { createAccessControl } from "better-auth/plugins/access";
import {
  adminAc,
  defaultStatements,
  ownerAc,
} from "better-auth/plugins/organization/access";

export const statements = {
  ...defaultStatements,
  // An agent token controls a whole Docker host, so only owners and admins hand them out.
  agent: ["read", "create", "delete"],
  audit: ["read"],
  // Where alerts go. Their secrets (bot tokens, webhook URLs) reach the hub, never the browser.
  channel: ["read", "create", "delete"],
  // deploy = edit files, plan, deploy; operate = start/stop/restart; exec = a shell in a container.
  stack: ["read", "deploy", "operate", "logs", "exec"],
} as const;

export const ac = createAccessControl(statements);

const manageAll = {
  agent: ["read"],
  audit: ["read"],
  stack: ["read", "deploy", "operate", "logs", "exec"],
} as const;

export const roles = {
  admin: ac.newRole({
    ...adminAc.statements,
    ...manageAll,
    agent: ["read", "create", "delete"],
    channel: ["read", "create", "delete"],
  }),
  // A client sees what runs for them, but never logs (they can hold secrets) or the audit trail.
  client: ac.newRole({ stack: ["read"] }),
  editor: ac.newRole({ ...manageAll, audit: [] }),
  owner: ac.newRole({
    ...ownerAc.statements,
    ...manageAll,
    agent: ["read", "create", "delete"],
    channel: ["read", "create", "delete"],
  }),
  viewer: ac.newRole({
    agent: ["read"],
    audit: ["read"],
    stack: ["read", "logs"],
  }),
};

export type OrgRole = keyof typeof roles;

export const ORG_ROLES = [
  "owner",
  "admin",
  "editor",
  "viewer",
  "client",
] as const satisfies readonly OrgRole[];

export type Permissions = {
  [K in keyof typeof statements]?: (typeof statements)[K][number][];
};

const isOrgRole = (name: string): name is OrgRole => name in roles;

/** Better Auth stores multi-role members as "a,b"; any role granting the permission wins. */
export const can = (memberRole: string, permissions: Permissions): boolean =>
  memberRole
    .split(",")
    .map((r) => r.trim())
    .filter(isOrgRole)
    .some((r) => roles[r].authorize(permissions).success);
