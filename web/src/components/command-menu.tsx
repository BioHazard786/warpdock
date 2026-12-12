import {
  IconBrightness,
  IconInfoCircle,
  IconLayoutSidebar,
  IconLogout,
  IconSearch,
  IconSettings,
} from "@tabler/icons-react";
import {
  useFormatForDisplay,
  useHotkey,
  useHotkeys,
} from "@tanstack/react-hotkeys";
import { useQuery } from "@tanstack/react-query";
import { useNavigate } from "@tanstack/react-router";
import { useState } from "react";

import { Button } from "@/components/ui/button";
import {
  Command,
  CommandDialog,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
  CommandShortcut,
} from "@/components/ui/command";
import { Kbd, KbdGroup } from "@/components/ui/kbd";
import { useSidebar } from "@/components/ui/sidebar";
import { visibleNav } from "@/lib/nav";
import { stacksQuery } from "@/lib/queries";
import { toggleTheme } from "@/lib/theme";

/** ⌘K palette plus G-sequence navigation (G then S = stacks). Lives in the app shell. */
export const CommandMenu = ({
  onSignOut,
  role,
  limited,
}: {
  onSignOut: () => void;
  role: string | undefined;
  limited: boolean;
}) => {
  const [open, setOpen] = useState(false);
  const navigate = useNavigate();
  const { toggleSidebar } = useSidebar();
  const format = useFormatForDisplay();
  const groups = visibleNav(role, limited);
  const { data: hosts } = useQuery({ ...stacksQuery, enabled: open });
  const stacks = hosts?.flatMap((h) =>
    h.stacks.map((s) => ({ agentId: h.id, host: h.name, name: s.name }))
  );

  useHotkey("Mod+K", () => setOpen((o) => !o), {
    meta: { name: "Command menu" },
    requireReset: true,
  });
  useHotkeys(
    groups.flatMap((g) =>
      g.items.map((n) => ({
        callback: () => navigate({ to: n.to }),
        hotkey: ["G", n.key] as const,
        options: { meta: { name: `Go to ${n.label}` } },
      }))
    )
  );

  const run = (action: () => unknown) => {
    setOpen(false);
    action();
  };

  return (
    <>
      <Button
        aria-keyshortcuts="Control+K Meta+K"
        className="text-muted-foreground min-w-0 flex-1 justify-start gap-2 sm:w-64 sm:flex-none"
        onClick={() => setOpen(true)}
        size="sm"
        variant="outline"
      >
        <IconSearch data-icon="inline-start" />
        Search or jump to…
        <KbdGroup className="ml-auto hidden sm:inline-flex">
          {format("Mod+K", { parts: true }).map((k) => (
            <Kbd key={k}>{k}</Kbd>
          ))}
        </KbdGroup>
      </Button>
      <CommandDialog onOpenChange={setOpen} open={open}>
        <Command>
          <CommandInput placeholder="Search stacks, pages and actions…" />
          <CommandList>
            <CommandEmpty>Nothing matches.</CommandEmpty>
            {stacks?.length ? (
              <CommandGroup heading="Stacks">
                {stacks.map((s) => (
                  <CommandItem
                    key={`${s.agentId}/${s.name}`}
                    keywords={[s.host]}
                    onSelect={() =>
                      run(() =>
                        navigate({
                          params: { agentId: s.agentId, stack: s.name },
                          to: "/stacks/$agentId/$stack",
                        })
                      )
                    }
                    value={`stack ${s.host} ${s.name}`}
                  >
                    {s.name}
                    <span className="text-muted-foreground truncate font-mono text-xs">
                      {s.host}
                    </span>
                  </CommandItem>
                ))}
              </CommandGroup>
            ) : null}
            {groups.map((g) => (
              <CommandGroup heading={g.group} key={g.group}>
                {g.items.map((n) => (
                  <CommandItem
                    key={n.to}
                    onSelect={() => run(() => navigate({ to: n.to }))}
                    value={`go ${n.label}`}
                  >
                    <n.icon className={g.tint} />
                    {n.label}
                    <CommandShortcut>{format(["G", n.key])}</CommandShortcut>
                  </CommandItem>
                ))}
              </CommandGroup>
            ))}
            <CommandSeparator />
            <CommandGroup heading="Actions">
              <CommandItem onSelect={() => run(toggleTheme)}>
                <IconBrightness />
                Toggle theme
                <CommandShortcut>D</CommandShortcut>
              </CommandItem>
              <CommandItem onSelect={() => run(toggleSidebar)}>
                <IconLayoutSidebar />
                Toggle sidebar
                <CommandShortcut>{format("Mod+B")}</CommandShortcut>
              </CommandItem>
              <CommandItem
                onSelect={() => run(() => navigate({ to: "/settings" }))}
              >
                <IconSettings />
                Settings
              </CommandItem>
              <CommandItem
                onSelect={() => run(() => navigate({ to: "/about" }))}
              >
                <IconInfoCircle />
                About
              </CommandItem>
              <CommandItem onSelect={() => run(onSignOut)}>
                <IconLogout />
                Sign out
              </CommandItem>
            </CommandGroup>
          </CommandList>
        </Command>
      </CommandDialog>
    </>
  );
};
