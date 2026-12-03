let context: AudioContext | null = null;

/**
 * Plays a soft two-tone chime (A5, then D6) through Web Audio: short and
 * gentle enough to hear often. Does nothing where Web Audio is missing.
 */
export function playChime(): void {
  if (typeof AudioContext === "undefined") return;
  context ??= new AudioContext();
  const ctx = context;
  // A context created before any user gesture starts suspended.
  if (ctx.state === "suspended") void ctx.resume().catch(() => {});
  const now = ctx.currentTime;

  const master = ctx.createGain();
  master.gain.setValueAtTime(0.12, now);
  master.connect(ctx.destination);

  tone(ctx, master, 880, now, 0.4, 0.4);
  tone(ctx, master, 1174.66, now + 0.1, 0.3, 0.5);

  setTimeout(() => master.disconnect(), 700);
}

function tone(
  ctx: AudioContext,
  out: AudioNode,
  frequency: number,
  start: number,
  peak: number,
  length: number,
): void {
  const osc = ctx.createOscillator();
  const gain = ctx.createGain();
  osc.type = "sine";
  osc.frequency.setValueAtTime(frequency, start);
  gain.gain.setValueAtTime(0.001, ctx.currentTime);
  gain.gain.setValueAtTime(peak, start);
  gain.gain.exponentialRampToValueAtTime(0.001, start + length);
  osc.connect(gain);
  gain.connect(out);
  osc.start(start);
  osc.stop(start + length);
}
