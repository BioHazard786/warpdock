import {
  IconBuildingPlus,
  IconInfoCircle,
  IconLogout,
  IconMoodPlus,
  IconSelector,
  IconSettings,
} from "@tabler/icons-react";
import {
  useQuery,
  useQueryClient,
  useSuspenseQuery,
} from "@tanstack/react-query";
import {
  Link,
  Outlet,
  createFileRoute,
  redirect,
  useRouter,
  useRouterState,
} from "@tanstack/react-router";
import { Fragment, useState } from "react";
import type { FormEvent } from "react";

import { CommandMenu } from "@/components/command-menu";
import { EntityAvatar } from "@/components/entity-avatar";
import { GithubLink } from "@/components/github-link";
import { EmptyState, PageHeader } from "@/components/status";
import { ThemeToggle } from "@/components/theme-toggle";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuGroup,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  Field,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Separator } from "@/components/ui/separator";
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarGroup,
  SidebarGroupLabel,
  SidebarHeader,
  SidebarInset,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarProvider,
  SidebarRail,
  SidebarTrigger,
  useSidebar,
} from "@/components/ui/sidebar";
import { Spinner } from "@/components/ui/spinner";
import { authClient } from "@/lib/auth-client";
import { slugify } from "@/lib/format";
import { visibleNav } from "@/lib/nav";
import { sessionQuery } from "@/lib/queries";
import { useAction } from "@/lib/use-action";
import { reloadWorkspace } from "@/lib/workspace";
import { needsSetupFn } from "@/server/functions/session";

type Session = NonNullable<
  Awaited<ReturnType<NonNullable<typeof sessionQuery.queryFn>>>
>;

const CreateWorkspace = ({ onDone }: { onDone: () => void }) => {
  const { busy, error, run } = useAction();
  const submit = (e: FormEvent<HTMLFormElement>) => {
    e.preventDefault();
    const name = String(new FormData(e.currentTarget).get("name"));
    return run(async () => {
      // A short random suffix keeps slugs unique across clients with the same name.
      const res = await authClient.organization.create({
        name,
        slug: `${slugify(name)}-${crypto.randomUUID().slice(0, 4)}`,
      });
      if (res.error) {
        return res.error.message ?? "Could not create the workspace.";
      }
      await authClient.organization.setActive({ organizationId: res.data.id });
      onDone();
    });
  };
  return (
    <form className="max-w-sm" onSubmit={submit}>
      <FieldGroup>
        <Field data-invalid={error ? true : undefined}>
          <FieldLabel htmlFor="ws-name">Workspace name</FieldLabel>
          <Input
            aria-invalid={error ? true : undefined}
            id="ws-name"
            name="name"
            placeholder="Acme Inc."
            required
          />
          {error ? <FieldError>{error}</FieldError> : null}
        </Field>
        <Field orientation="horizontal">
          <Button disabled={busy} type="submit">
            {busy ? <Spinner data-icon="inline-start" /> : null}
            Create workspace
          </Button>
        </Field>
      </FieldGroup>
    </form>
  );
};

/** Pixel wordmark with a live pulse; hides when the sidebar collapses to icons. */
const Wordmark = () => (
  <Link
    className="flex items-center gap-2.5 px-2 py-1.5 group-data-[collapsible=icon]:hidden"
    to="/"
  >
    <span aria-hidden className="relative inline-flex size-2">
      <span className="bg-up absolute inset-0 animate-ping rounded-full opacity-60" />
      <span className="bg-up relative size-full rounded-full" />
    </span>
    <span className="font-pixel text-lg leading-none tracking-wide">
      warpdock
    </span>
  </Link>
);

const WorkspaceSwitcher = ({
  session,
  onCreate,
  onSwitch,
}: {
  onCreate: () => void;
  onSwitch: (id: string) => void;
  session: Session;
}) => {
  const { actor, organizations, user } = session;
  const current = organizations.find((o) => o.id === actor?.orgId);
  if (organizations.length === 0) {
    return null;
  }
  return (
    <SidebarMenu>
      <SidebarMenuItem>
        <DropdownMenu>
          <DropdownMenuTrigger render={<SidebarMenuButton size="lg" />}>
            <EntityAvatar
              className="size-8"
              kind="workspace"
              name={current?.name ?? "workspace"}
            />
            <span className="grid flex-1 text-left leading-tight">
              <span className="truncate font-medium">
                {current?.name ?? "Pick a workspace"}
              </span>
              <span className="text-muted-foreground truncate font-mono text-xs">
                {current?.role ?? "—"}
              </span>
            </span>
            <IconSelector className="ml-auto" />
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start" className="min-w-56">
            <DropdownMenuGroup>
              <DropdownMenuLabel>Workspaces</DropdownMenuLabel>
              {organizations.map((o) => (
                <DropdownMenuItem key={o.id} onClick={() => onSwitch(o.id)}>
                  <EntityAvatar
                    className="size-5"
                    kind="workspace"
                    name={o.name}
                  />
                  <span className="truncate">{o.name}</span>
                  <span className="text-muted-foreground ml-auto font-mono text-xs">
                    {o.role}
                  </span>
                </DropdownMenuItem>
              ))}
            </DropdownMenuGroup>
            {user.isAdmin ? (
              <>
                <DropdownMenuSeparator />
                <DropdownMenuGroup>
                  <DropdownMenuItem onClick={onCreate}>
                    <IconBuildingPlus />
                    New workspace
                  </DropdownMenuItem>
                </DropdownMenuGroup>
              </>
            ) : null}
          </DropdownMenuContent>
        </DropdownMenu>
      </SidebarMenuItem>
    </SidebarMenu>
  );
};

const UserMenu = ({
  onSignOut,
  user,
}: {
  onSignOut: () => void;
  user: Session["user"];
}) => (
  <SidebarMenu>
    <SidebarMenuItem>
      <DropdownMenu>
        <DropdownMenuTrigger render={<SidebarMenuButton size="lg" />}>
          <EntityAvatar className="size-8" name={user.name} />
          <span className="grid flex-1 text-left leading-tight">
            <span className="truncate font-medium">{user.name}</span>
            <span className="text-muted-foreground truncate text-xs">
              {user.email}
            </span>
          </span>
          <IconSelector className="ml-auto" />
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="min-w-56" side="top">
          <DropdownMenuGroup>
            <DropdownMenuLabel className="flex items-center gap-2">
              <EntityAvatar className="size-6" name={user.name} />
              <span className="truncate">{user.email}</span>
            </DropdownMenuLabel>
          </DropdownMenuGroup>
          <DropdownMenuSeparator />
          <DropdownMenuGroup>
            <DropdownMenuItem render={<Link to="/settings" />}>
              <IconSettings />
              Settings
            </DropdownMenuItem>
            <DropdownMenuItem render={<Link to="/about" />}>
              <IconInfoCircle />
              About
            </DropdownMenuItem>
            <DropdownMenuItem onClick={onSignOut}>
              <IconLogout />
              Sign out
            </DropdownMenuItem>
          </DropdownMenuGroup>
        </DropdownMenuContent>
      </DropdownMenu>
    </SidebarMenuItem>
  </SidebarMenu>
);

const isActive = (path: string, to: string) =>
  to === "/" ? path === "/" || path.startsWith("/stacks") : path.startsWith(to);

const NavMenu = ({
  role,
  limited,
}: {
  role: string | undefined;
  limited: boolean;
}) => {
  const path = useRouterState({ select: (s) => s.location.pathname });
  const { setOpenMobile } = useSidebar();
  return (
    <>
      {visibleNav(role, limited).map((g) => (
        <SidebarGroup key={g.group}>
          <SidebarGroupLabel className="font-mono tracking-wider uppercase">
            {g.group}
          </SidebarGroupLabel>
          <SidebarMenu>
            {g.items.map((n) => (
              <SidebarMenuItem key={n.to}>
                <SidebarMenuButton
                  isActive={isActive(path, n.to)}
                  render={
                    <Link onClick={() => setOpenMobile(false)} to={n.to} />
                  }
                  tooltip={n.label}
                >
                  <n.icon className={g.tint} />
                  <span>{n.label}</span>
                </SidebarMenuButton>
              </SidebarMenuItem>
            ))}
          </SidebarMenu>
        </SidebarGroup>
      ))}
    </>
  );
};

/** Someone who signed up through the provider from /login still has their invitation to accept. */
const NoWorkspace = () => {
  const { data: invitationId } = useQuery({
    queryFn: async () => {
      const res = await authClient.organization.listUserInvitations();
      const open = res.data?.find(
        (i) => i.status === "pending" && new Date(i.expiresAt) > new Date()
      );
      return open?.id ?? null;
    },
    queryKey: ["my-invitation"],
  });
  return (
    <EmptyState icon={IconMoodPlus} title="No workspace yet">
      {invitationId ? (
        <Link
          className="underline"
          params={{ id: invitationId }}
          to="/invite/$id"
        >
          You have an invitation. Open it to join.
        </Link>
      ) : (
        "You are not a member of any workspace. Ask an admin to invite you."
      )}
    </EmptyState>
  );
};

const AppLayout = () => {
  const { data: session } = useSuspenseQuery(sessionQuery);
  const router = useRouter();
  const queryClient = useQueryClient();
  const [creating, setCreating] = useState(false);

  const refresh = async () => {
    await reloadWorkspace(queryClient, () => router.navigate({ to: "/" }));
    setCreating(false);
  };
  const switchTo = async (organizationId: string) => {
    await authClient.organization.setActive({ organizationId });
    await refresh();
  };
  const signOut = async () => {
    await authClient.signOut();
    queryClient.clear();
    await router.navigate({ to: "/login" });
  };

  if (!session) {
    return null;
  }
  const { actor, user } = session;
  const limited = Boolean(actor?.grants);

  return (
    <SidebarProvider>
      <Sidebar collapsible="icon" variant="inset">
        <SidebarHeader>
          <Wordmark />
          <WorkspaceSwitcher
            onCreate={() => setCreating(true)}
            onSwitch={switchTo}
            session={session}
          />
        </SidebarHeader>
        <SidebarContent>
          <NavMenu limited={limited} role={actor?.role} />
        </SidebarContent>
        <SidebarFooter>
          <UserMenu onSignOut={signOut} user={user} />
        </SidebarFooter>
        <SidebarRail />
      </Sidebar>
      {/* The panel keeps its height and scrolls inside, so all four corners stay rounded. */}
      <SidebarInset className="min-w-0 md:h-[calc(100svh-1rem)] md:overflow-hidden print:h-auto print:overflow-visible">
        <header className="bg-background/90 sticky top-0 z-10 flex h-14 shrink-0 items-center gap-2 border-b px-4 backdrop-blur print:hidden">
          <SidebarTrigger />
          <Separator className="mr-1 h-4 self-center!" orientation="vertical" />
          <CommandMenu
            limited={limited}
            onSignOut={signOut}
            role={actor?.role}
          />
          <div className="ml-auto flex items-center gap-1">
            <GithubLink />
            <ThemeToggle />
          </div>
        </header>
        <div
          className="flex-1 scrollbar-thin md:overflow-y-auto print:overflow-visible"
          data-scroll-restoration-id="app"
          id="app-scroll"
        >
          <div className="mx-auto flex w-full max-w-5xl flex-col px-4 pt-10 pb-16 sm:px-8">
            {creating || (!actor && user.isAdmin) ? (
              <section>
                <PageHeader
                  description="Each client gets its own workspace with its own hosts, stacks and members."
                  title="New workspace"
                />
                <CreateWorkspace onDone={refresh} />
              </section>
            ) : null}
            {!(creating || actor) && !user.isAdmin ? <NoWorkspace /> : null}
            {actor && !creating ? (
              // Keyed: another workspace starts with fresh page state.
              <Fragment key={actor.orgId}>
                <Outlet />
              </Fragment>
            ) : null}
          </div>
        </div>
      </SidebarInset>
    </SidebarProvider>
  );
};

export const Route = createFileRoute("/_app")({
  beforeLoad: async ({ context, location }) => {
    const session = await context.queryClient.fetchQuery(sessionQuery);
    if (!session) {
      if (await needsSetupFn()) {
        throw redirect({ to: "/setup" });
      }
      throw redirect({ search: { redirect: location.href }, to: "/login" });
    }
    return { actor: session.actor };
  },
  component: AppLayout,
});
