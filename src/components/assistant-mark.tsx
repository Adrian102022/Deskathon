export function AssistantMark({
  size = 32,
  active = false,
  paused = false,
}: Readonly<{
  size?: number;
  active?: boolean;
  paused?: boolean;
}>) {
  return (
    <span
      className="relative inline-grid shrink-0 place-items-center rounded-xl border border-outline/80 bg-primary-soft/80"
      style={{ width: size, height: size }}
      aria-hidden="true"
    >
      <svg
        width={Math.round(size * 0.68)}
        height={Math.round(size * 0.68)}
        viewBox="0 0 24 24"
        fill="none"
        className={active ? "agent-pulse" : undefined}
        data-paused={paused ? "true" : undefined}
      >
        <circle cx="12" cy="12" r="3.2" fill="#22D3EE" />
        <circle cx="12" cy="4" r="1.4" fill="#60A5FA" />
        <circle cx="12" cy="20" r="1.4" fill="#60A5FA" />
        <circle cx="4" cy="12" r="1.4" fill="#60A5FA" />
        <circle cx="20" cy="12" r="1.4" fill="#60A5FA" />
        <circle cx="6.34" cy="6.34" r="1.15" fill="#93C5FD" opacity="0.85" />
        <circle cx="17.66" cy="6.34" r="1.15" fill="#22D3EE" opacity="0.85" />
        <circle cx="6.34" cy="17.66" r="1.15" fill="#22D3EE" opacity="0.85" />
        <circle cx="17.66" cy="17.66" r="1.15" fill="#93C5FD" opacity="0.85" />
      </svg>
    </span>
  );
}
