import { cn } from "@/lib/utils";

type VaultRunLogoProps = {
  className?: string;
  markClassName?: string;
  /** Show the wordmark next to the mark (default true). */
  wordmark?: boolean;
  size?: "sm" | "md" | "lg";
};

const markSize = { sm: "w-6 h-6 text-[10px]", md: "w-7 h-7 text-[11px]", lg: "w-12 h-12 text-sm" };
const textSize = { sm: "text-sm", md: "text-base", lg: "text-xl" };

/** Landing-page brand: boxed `>_` mark + VaultRun wordmark. */
export function VaultRunLogo({
  className,
  markClassName,
  wordmark = true,
  size = "md",
}: VaultRunLogoProps) {
  return (
    <span className={cn("inline-flex items-center gap-2.5", className)}>
      <span
        aria-hidden="true"
        className={cn(
          "shrink-0 grid place-items-center rounded-[4px] border-[1.5px] border-slate-200 bg-[#0a0a0a] font-mono font-bold text-slate-100 leading-none",
          markSize[size],
          markClassName
        )}
      >
        &gt;_
      </span>
      {wordmark && (
        <span className={cn("font-semibold text-slate-100 tracking-tight", textSize[size])}>
          VaultRun
        </span>
      )}
    </span>
  );
}
