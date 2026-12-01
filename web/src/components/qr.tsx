import { cn } from "cn";
import { renderSVG } from "uqr";

/** Always dark-on-white: scanners read it best, whatever the page theme is. Same frame as warpdrop's. */
export const Qr = ({
  alt,
  className,
  value,
}: {
  alt: string;
  className?: string;
  value: string;
}) => (
  <img
    alt={alt}
    className={cn(
      "ring-foreground/10 size-46 shrink-0 rounded-xl bg-white p-3 ring-1",
      className
    )}
    src={`data:image/svg+xml;utf8,${encodeURIComponent(
      renderSVG(value, {
        blackColor: "#0a0a0a",
        border: 0,
        ecc: "M",
        whiteColor: "#ffffff",
      })
    )}`}
  />
);
