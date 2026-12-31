import { cn } from "@/lib/utils";

type VaultRunLogoProps = {
  className?: string;
  markClassName?: string;
  /** Show the wordmark next to the mark (default true). */
  wordmark?: boolean;
  size?: "sm" | "md" | "lg";
};

const markPx = { sm: 24, md: 28, lg: 48 };
const textSize = { sm: "text-sm", md: "text-base", lg: "text-xl" };

/** Brand mark from `/brand/mark.svg` + VaultRun wordmark (matches vaultrun.dev). */
export function VaultRunLogo({
  className,
  markClassName,
  wordmark = true,
  size = "md",
}: VaultRunLogoProps) {
  const px = markPx[size];
  return (
    <span className={cn("inline-flex items-center gap-2.5", className)}>
      {/* eslint-disable-next-line @next/next/no-img-element -- local SVG brand mark */}
      <img
        src="/brand/mark.svg"
        alt=""
        width={px}
        height={px}
        className={cn("shrink-0 rounded-[4px]", markClassName)}
        aria-hidden="true"
      />
      {wordmark && (
        <span className={cn("font-semibold tracking-tight text-[#f2f2f2]", textSize[size])}>
          VaultRun
        </span>
      )}
    </span>
  );
}
