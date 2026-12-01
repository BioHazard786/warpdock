import BoringAvatar from "boring-avatars";
import { cn } from "cn";

import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";

// The pastel series palette, so generated avatars sit in the same colour world as the charts.
const COLORS = ["#38bdf8", "#fb923c", "#a78bfa", "#fbbf24", "#f472b6"];

const VARIANT = { host: "pixel", user: "beam", workspace: "marble" } as const;

/** Deterministic generated avatar: beams for people, marble tiles for workspaces, pixels for hosts. */
export const EntityAvatar = ({
  className,
  image,
  kind = "user",
  name,
}: {
  className?: string;
  image?: string | null;
  kind?: keyof typeof VARIANT;
  name: string;
}) => (
  <Avatar
    className={cn(kind !== "user" && "rounded-md after:rounded-md", className)}
  >
    {image ? (
      <AvatarImage
        alt=""
        // A logo may be wide: fit it, never crop it.
        className={cn(kind !== "user" && "rounded-md object-contain")}
        src={image}
      />
    ) : null}
    <AvatarFallback
      className={cn("overflow-hidden", kind !== "user" && "rounded-md")}
    >
      <BoringAvatar
        // Beats the svg sizing rules of menus and sidebar buttons.
        className="size-full!"
        colors={COLORS}
        name={name}
        square={kind !== "user"}
        title={false}
        variant={VARIANT[kind]}
      />
    </AvatarFallback>
  </Avatar>
);
