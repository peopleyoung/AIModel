import { cn } from "../../lib/utils";

interface MulticaIconProps extends React.ComponentProps<"span"> {
  /**
   * If true, play a subtle entrance animation.
   */
  animate?: boolean;
  /**
   * If true, disable hover motion.
   */
  noSpin?: boolean;
  /**
   * If true, show a border around the icon.
   */
  bordered?: boolean;
  /**
   * Size of the bordered icon: "sm" (default), "md", "lg"
   */
  size?: "sm" | "md" | "lg";
}

const borderedSizes = {
  sm: { wrapper: "p-1.5", icon: "size-3.5" },
  md: { wrapper: "p-2", icon: "size-4" },
  lg: { wrapper: "p-2.5", icon: "size-5" },
};

function BrandMarkSvg({ className }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 32 32"
      fill="none"
      xmlns="http://www.w3.org/2000/svg"
      className={cn("size-full", className)}
      aria-hidden="true"
    >
      {/* AIModel geometric multi-agent triad & workflow hub */}
      <path
        d="M16 4L27 10.5V21.5L16 28L5 21.5V10.5L16 4Z"
        stroke="currentColor"
        strokeWidth="2.4"
        strokeLinejoin="round"
      />
      <path
        d="M16 11.5L21.5 21H10.5L16 11.5Z"
        fill="currentColor"
      />
      <circle cx="16" cy="4" r="2.2" fill="currentColor" />
      <circle cx="27" cy="21.5" r="2.2" fill="currentColor" />
      <circle cx="5" cy="21.5" r="2.2" fill="currentColor" />
    </svg>
  );
}

/**
 * AIModel geometric brand emblem. Adapts automatically to light/dark themes
 * via currentColor.
 */
export function MulticaIcon({
  className,
  animate: _animate = false,
  noSpin: _noSpin = false,
  bordered = false,
  size = "sm",
  ...props
}: MulticaIconProps) {
  if (bordered) {
    const sizeConfig = borderedSizes[size];
    return (
      <span
        className={cn(
          "inline-flex items-center justify-center border border-border rounded-md",
          sizeConfig.wrapper,
          className
        )}
        aria-hidden="true"
        {...props}
      >
        <span className={cn("block", sizeConfig.icon)}>
          <BrandMarkSvg />
        </span>
      </span>
    );
  }

  return (
    <span
      className={cn("inline-flex items-center justify-center size-[1em]", className)}
      aria-hidden="true"
      {...props}
    >
      <BrandMarkSvg />
    </span>
  );
}
