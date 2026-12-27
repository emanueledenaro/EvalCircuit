import { PointerEvent, useEffect, useRef, useState } from 'react';

export type ScrollMark = {
  /** Which elements of the page to mark. */
  selector: string;
  /** `section` is a quiet line, `here` is what is open now, `fail` is what went wrong. */
  kind: 'section' | 'here' | 'fail';
  /** What to call an element. Without it, its own text. */
  name?: (element: HTMLElement) => string;
};
export type ScrollMapProps = { marks: ScrollMark[] };

type Mark = { at: number; kind: ScrollMark['kind']; text: string; element: HTMLElement };

const WEIGHT = { section: 0, here: 1, fail: 2 };
/** Marks closer than this become one, and the one that matters most wins. */
const APART = 5;
/** Above this a map is only noise. */
const MOST = 400;
const EDGE = 4;

/**
 * The scrollbar of the page, and a map of it: where you are, the sections, what went wrong.
 * Only for a mouse. Touch, high contrast and printing keep what the system gives.
 * The page still scrolls by itself, so keyboard and screen readers lose nothing.
 */
export function ScrollMap({ marks }: ScrollMapProps) {
  const [on, setOn] = useState(false);
  const [found, setFound] = useState<Mark[]>([]);
  const [tip, setTip] = useState<{ y: number; text: string; fail: boolean } | null>(null);
  const [dragging, setDragging] = useState(false);
  const track = useRef<HTMLDivElement>(null);
  const thumb = useRef<HTMLDivElement>(null);
  /** Where the thumb was taken, and whether it has moved since. */
  const grip = useRef({ inside: 0, from: 0, moved: false });
  const wanted = useRef(marks);
  wanted.current = marks;

  useEffect(() => {
    const mouse = window.matchMedia('(hover: hover) and (pointer: fine)');
    const contrast = window.matchMedia('(forced-colors: active)');
    const decide = () => setOn(mouse.matches && !contrast.matches);
    decide();
    mouse.addEventListener('change', decide);
    contrast.addEventListener('change', decide);
    return () => {
      mouse.removeEventListener('change', decide);
      contrast.removeEventListener('change', decide);
    };
  }, []);

  const size = () => {
    const page = document.documentElement;
    const room = page.clientHeight - EDGE * 2;
    const long = page.scrollHeight;
    const thumbLong = Math.min(room, Math.max(44, (room * page.clientHeight) / long));
    return { room, long, thumbLong, hidden: long - page.clientHeight };
  };

  useEffect(() => {
    if (!on) return;
    const page = document.documentElement;
    page.classList.add('sc-mapped');
    let frame = 0;
    let wait = 0;

    const place = () => {
      frame = 0;
      const { room, thumbLong, hidden } = size();
      if (!track.current || !thumb.current) return;
      track.current.hidden = hidden < 2;
      thumb.current.style.height = `${thumbLong}px`;
      const part = hidden > 0 ? Math.min(1, Math.max(0, window.scrollY / hidden)) : 0;
      thumb.current.style.transform = `translateY(${part * (room - thumbLong)}px)`;
    };
    const move = () => {
      frame ||= requestAnimationFrame(place);
    };
    const look = () => {
      const { room, long } = size();
      const all: Mark[] = [];
      for (const mark of wanted.current) {
        for (const element of document.querySelectorAll<HTMLElement>(mark.selector)) {
          if (all.length >= MOST) break;
          const box = element.getBoundingClientRect();
          if (box.height === 0) continue;
          const text = (mark.name ? mark.name(element) : element.innerText).replace(/\s+/g, ' ').trim();
          all.push({ at: ((box.top + window.scrollY) / long) * room, kind: mark.kind, text, element });
        }
      }
      all.sort((a, b) => a.at - b.at);
      const kept: Mark[] = [];
      for (const mark of all) {
        const last = kept[kept.length - 1];
        if (!last || mark.at - last.at >= APART) kept.push(mark);
        else if (WEIGHT[mark.kind] > WEIGHT[last.kind]) kept[kept.length - 1] = mark;
      }
      setFound(kept);
      place();
    };
    const later = () => {
      clearTimeout(wait);
      wait = window.setTimeout(look, 120);
    };

    look();
    const resized = new ResizeObserver(later);
    resized.observe(document.body);
    const changed = new MutationObserver((list) => {
      // Its own redraws do not count, or it would never stop looking.
      if (list.some((m) => !track.current?.contains(m.target))) later();
    });
    changed.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ['open'] });
    window.addEventListener('scroll', move, { passive: true });
    window.addEventListener('resize', later);
    return () => {
      page.classList.remove('sc-mapped');
      cancelAnimationFrame(frame);
      clearTimeout(wait);
      resized.disconnect();
      changed.disconnect();
      window.removeEventListener('scroll', move);
      window.removeEventListener('resize', later);
    };
  }, [on]);

  if (!on) return null;

  const height = (e: PointerEvent) => e.clientY - track.current!.getBoundingClientRect().top;
  const near = (y: number) => {
    const close = found.filter((m) => Math.abs(m.at - y) <= 7);
    return close.sort((a, b) => WEIGHT[b.kind] - WEIGHT[a.kind] || Math.abs(a.at - y) - Math.abs(b.at - y))[0];
  };
  const tell = (y: number, only?: Mark) => {
    const mark = only || [...found].reverse().find((m) => m.kind === 'section' && m.at <= y + 1);
    setTip(mark ? { y, text: mark.text, fail: mark.kind === 'fail' } : null);
  };
  const jump = (top: number) => {
    const calm = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    window.scrollTo({ top, behavior: calm ? 'auto' : 'smooth' });
  };
  const visit = (mark: Mark) => jump(mark.element.getBoundingClientRect().top + window.scrollY - 24);

  return (
    <div
      ref={track}
      className={dragging ? 'sc-map dragging' : 'sc-map'}
      aria-hidden="true"
      onPointerDown={(e) => {
        if (e.button !== 0) return;
        // Keeps the focus and the selected text where they are.
        e.preventDefault();
        const y = height(e);
        const bar = thumb.current!.getBoundingClientRect();
        if (e.clientY >= bar.top && e.clientY <= bar.bottom) {
          grip.current = { inside: e.clientY - bar.top, from: e.clientY, moved: false };
          e.currentTarget.setPointerCapture(e.pointerId);
          setDragging(true);
          return;
        }
        const mark = near(y);
        if (mark) visit(mark);
        else jump((y / size().room) * size().long - window.innerHeight / 2);
      }}
      onPointerMove={(e) => {
        const y = height(e);
        if (!dragging) {
          tell(y, near(y));
          return;
        }
        if (Math.abs(e.clientY - grip.current.from) > 3) grip.current.moved = true;
        if (!grip.current.moved) return;
        const { room, thumbLong, hidden } = size();
        const top = ((y - grip.current.inside) / Math.max(1, room - thumbLong)) * hidden;
        window.scrollTo({ top, behavior: 'instant' });
        const { long } = size();
        // Names the part being read, not the one just left above.
        tell(((window.scrollY + window.innerHeight / 4) / long) * room);
      }}
      onPointerUp={(e) => {
        // A click on a mark that the thumb covers is still a click on the mark.
        const mark = dragging && !grip.current.moved ? near(height(e)) : undefined;
        setDragging(false);
        if (mark) visit(mark);
      }}
      onLostPointerCapture={() => setDragging(false)}
      onPointerLeave={() => !dragging && setTip(null)}
    >
      <div ref={thumb} className="thumb" />
      {found.map((m, i) => (
        <i key={i} className={m.kind} style={{ top: m.at }} />
      ))}
      {tip && tip.text && (
        <span className={tip.fail ? 'tip fail' : 'tip'} style={{ top: `clamp(16px, ${tip.y}px, 100% - 16px)` }}>
          {tip.text}
        </span>
      )}
    </div>
  );
}
