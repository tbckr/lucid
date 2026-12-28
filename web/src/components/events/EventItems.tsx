import { useDraggable } from '@dnd-kit/core'
import { isSameMinute } from 'date-fns'
import { createLucideIcon, RepeatIcon, type LucideProps } from 'lucide-react'
import { useCallback, type CSSProperties, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { Spinner } from '@/components/ui/spinner'
import { ringStyle, useDndState } from '@/components/dnd/dndState'
import { type EventColors } from '@/hooks/useCalendarColors'
import { type DragBinding, type DragData, type ScopePreview } from '@/lib/dnd'
import { eventTitle, type CalEvent } from '@/lib/events'
import { formatShortTime, type FormatPrefs } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useUi } from '@/stores/ui'

/*
 * A one-line block of the time grid (FR-07): its title wins over its time in a narrow `@container` (the block's
 * content box, inside its padding), so the title keeps about four characters; the block's name, its details and its
 * place in the grid still say the time. The repeat mark stays: it says whether the block repeats or was changed on
 * its own (FR-17), which nothing else in the grid shows.
 */
export const BLOCK_TIME_IF_ROOM = '@max-[6rem]:hidden'

/**
 * Draggable + clickable wrapper shared by all event renderings. Enter opens
 * the details popover (`onOpen` opens them elsewhere instead); Space starts a
 * keyboard drag (dnd-kit).
 *
 * While a dropped event of a series waits for the answer which events move
 * (FR-10, FR-17), nothing can be dragged, its tile anchors the question, and
 * `ringed` marks the tiles the answer in focus would move.
 */
function useEventInteraction(event: CalEvent, drag: DragBinding, onOpen?: (event: CalEvent) => void) {
  const openDetail = useUi((s) => s.openDetail)
  const { pendingKeys, pendingSeries, scope, scopeAnchor } = useDndState()
  const pending = pendingKeys.has(event.key) || pendingSeries.has(event.id)
  const asked = scope?.kind === 'event' && scope.key === event.key
  const ringed = asked || (scope !== null && reaches(scope, event))
  // The drag overlay shows the dropped event for a moment after the drop, then is gone: as the
  // one tile of it that can't be dragged, it doesn't anchor the question.
  const anchors = asked && !drag.disabled
  const { attributes, listeners, setNodeRef, isDragging } = useDraggable({
    id: drag.id,
    data: drag.data,
    disabled: drag.disabled || pending || scope !== null,
  })
  const anchorRef = useCallback(
    (el: HTMLElement | null) => {
      setNodeRef(el)
      scopeAnchor(el)
    },
    [setNodeRef, scopeAnchor],
  )
  const open = (anchor: HTMLElement) => {
    if (onOpen) onOpen(event)
    else openDetail({ item: event, anchor })
  }
  const onClick = (e: MouseEvent<HTMLElement>) => {
    e.stopPropagation()
    open(e.currentTarget)
  }
  const onKeyDown = (e: KeyboardEvent<HTMLElement>) => {
    // While a keyboard drag is active, Enter drops (handled by dnd-kit).
    if (e.key === 'Enter' && !isDragging) {
      e.preventDefault()
      e.stopPropagation()
      open(e.currentTarget)
      return
    }
    listeners?.onKeyDown?.(e)
  }
  return {
    ref: anchors ? anchorRef : setNodeRef,
    props: {
      ...attributes,
      ...listeners,
      // dnd-kit sets role="button"; we render real buttons.
      role: undefined,
      'aria-roledescription': drag.disabled ? undefined : attributes['aria-roledescription'],
      onClick,
      onKeyDown,
      'aria-busy': pending || undefined,
      'data-event-key': event.key,
      'data-calendar-id': event.calendarId,
    },
    isDragging,
    pending,
    ringed,
  }
}

/**
 * Whether the option of the scope question with the focus or the pointer reaches `event` too
 * (FR-17): "All events" every event of the series, "This and following events" those of it from
 * the asked one on, by recurrence ID, which an event changed on its own keeps.
 */
function reaches(scope: ScopePreview, event: CalEvent): boolean {
  if (scope.kind !== 'event' || scope.id !== event.id) return false
  switch (scope.reach) {
    case 'all':
      return true
    case 'following':
      return !!event.recurrenceId && Date.parse(event.recurrenceId) >= Date.parse(scope.from)
    case 'this':
    case null:
      return false
  }
}

/**
 * Lucide's `repeat` with a filled dot top right in place of its top arrowhead (FR-17): a dot
 * drawn over the arrowhead merges with it at the 12-16 px the glyph is shown at.
 */
const RepeatChangedIcon = createLucideIcon('repeat-changed', [
  ['path', { d: 'M3 11v-1a4 4 0 0 1 4-4h7', key: 'top' }],
  ['circle', { cx: '19', cy: '6', r: '3', fill: 'currentColor', stroke: 'none', key: 'dot' }],
  ['path', { d: 'm7 22-4-4 4-4', key: 'arrow' }],
  ['path', { d: 'M21 13v1a4 4 0 0 1-4 4H3', key: 'bottom' }],
])

/**
 * The repeat glyph of an event of a series; `modified` (FR-17): the event was changed
 * individually, which a filled dot top right marks. One SVG in `currentColor`, the same size.
 */
export function RepeatGlyph({ modified = false, ...props }: LucideProps & { modified?: boolean }) {
  const Icon = modified ? RepeatChangedIcon : RepeatIcon
  return <Icon {...props} />
}

/**
 * Marks a recurring event or task (FR-16, FR-17); nothing for a single one.
 * `modified`: the event is an occurrence of a series an override visibly
 * changed (FR-17); the glyph gets a filled dot, the color stays `currentColor`.
 * `detached`: the task was a repeat of a series, made a task of its own
 * ("Only this repeat", FR-17). It no longer repeats, but is marked like an
 * event changed on its own, and named for what it is instead of `label`.
 */
export function RecurringMark({
  recurring,
  modified,
  detached = false,
  label,
  className,
}: {
  recurring: boolean
  modified?: boolean
  detached?: boolean
  label: string
  className?: string
}) {
  const { t } = useTranslation()
  if (!recurring && !detached) return null
  return (
    <RepeatGlyph
      modified={detached || modified}
      className={cn('size-3 shrink-0 opacity-70', className)}
      role="img"
      aria-label={detached ? t('tasks.detached') : label}
    />
  )
}

/** Single-day timed event in the month grid: dot, time, title. */
export function EventChip({
  event,
  colors,
  prefs,
  drag,
  className,
  onOpen,
}: {
  event: CalEvent
  colors: EventColors
  prefs: FormatPrefs
  drag: DragBinding
  className?: string
  /** Opens the details elsewhere, e.g. at the "+N" button whose list closes. */
  onOpen?: (event: CalEvent) => void
}) {
  const { t } = useTranslation()
  const { ref, props, isDragging, pending, ringed } = useEventInteraction(event, drag, onOpen)
  const title = eventTitle(event, t('event.untitled'))
  return (
    <button
      ref={ref}
      type="button"
      {...props}
      aria-label={t('event.chipLabel', { title, time: formatShortTime(event.startsAt, prefs) })}
      className={cn(
        'group flex h-5 w-full min-w-0 items-center gap-1.5 rounded-sm px-1.5 text-left text-xs leading-none outline-none hover:bg-muted focus-visible:ring-2 focus-visible:ring-ring',
        isDragging && 'opacity-40',
        ringed && 'ring-2',
        className,
      )}
      style={ringStyle(ringed, colors)}
    >
      {pending ? (
        <Spinner className="size-3" />
      ) : (
        <span className="size-2 shrink-0 rounded-full" style={{ backgroundColor: colors.solid }} aria-hidden />
      )}
      <span className="tabular shrink-0 text-muted-foreground max-sm:hidden">{formatShortTime(event.startsAt, prefs)}</span>
      <span className="truncate font-medium">{title}</span>
      {/* The month grid's chips are the tightest tiles: only an exception earns the mark here (FR-17). */}
      <RecurringMark recurring={event.recurring && event.modified} modified={event.modified} label={t('event.modified')} />
    </button>
  )
}

/** All-day / multi-day bar. */
export function EventBar({
  event,
  colors,
  drag,
  continuesBefore = false,
  continuesAfter = false,
  className,
  style,
  prefs,
  onOpen,
}: {
  event: CalEvent
  colors: EventColors
  drag: DragBinding
  continuesBefore?: boolean
  continuesAfter?: boolean
  className?: string
  style?: CSSProperties
  prefs: FormatPrefs
  /** Opens the details elsewhere, e.g. at the "+N" button whose list closes. */
  onOpen?: (event: CalEvent) => void
}) {
  const { t } = useTranslation()
  const { ref, props, isDragging, pending, ringed } = useEventInteraction(event, drag, onOpen)
  const title = eventTitle(event, t('event.untitled'))
  return (
    <button
      ref={ref}
      type="button"
      {...props}
      aria-label={
        event.allDay ? t('event.allDayLabel', { title }) : t('event.chipLabel', { title, time: formatShortTime(event.startsAt, prefs) })
      }
      className={cn(
        'flex h-5 min-w-0 items-center gap-1 px-1.5 text-left text-xs leading-none font-medium outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 focus-visible:ring-offset-surface',
        continuesBefore ? 'rounded-l-none' : 'rounded-l-sm',
        continuesAfter ? 'rounded-r-none' : 'rounded-r-sm',
        isDragging && 'opacity-40',
        // The bar is filled with the ring's color: the offset sets the ring apart from it.
        ringed && 'ring-2 ring-offset-1 ring-offset-surface',
        className,
      )}
      style={{ backgroundColor: colors.solid, color: colors.onSolid, ...ringStyle(ringed, colors), ...style }}
    >
      {pending && <Spinner className="size-3" />}
      {!event.allDay && !continuesBefore && (
        <span className="tabular shrink-0 opacity-85">{formatShortTime(event.startsAt, prefs)}</span>
      )}
      <span className="truncate">{title}</span>
      <RecurringMark
        recurring={event.recurring}
        modified={event.modified}
        label={t(event.modified ? 'event.modified' : 'event.recurring')}
      />
    </button>
  )
}

/** Timed event block in the week/day grid. */
export function TimedBlock({
  event,
  colors,
  prefs,
  drag,
  style,
  size,
  children,
}: {
  event: CalEvent
  colors: EventColors
  prefs: FormatPrefs
  drag: DragBinding
  style?: CSSProperties
  /** Available height decides how much text fits. */
  size: 'xs' | 'sm' | 'md'
  children?: ReactNode
}) {
  const compact = size === 'xs'
  const { t } = useTranslation()
  const { ref, props, isDragging, pending, ringed } = useEventInteraction(event, drag)
  const title = eventTitle(event, t('event.untitled'))
  const start = formatShortTime(event.startsAt, prefs)
  const time = isSameMinute(event.startsAt, event.endsAt) ? start : `${start} – ${formatShortTime(event.endsAt, prefs)}`
  return (
    <div
      className={cn('absolute px-px', isDragging && 'opacity-40')}
      style={{ ...style, color: colors.onTint }}
    >
      <button
        ref={ref}
        type="button"
        {...props}
        aria-label={t('event.chipLabel', { title, time })}
        className={cn(
          'relative flex size-full min-h-0 flex-col overflow-hidden rounded-md border-l-[3px] px-1.5 text-left text-xs outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-offset-1 focus-visible:ring-offset-surface',
          compact ? 'flex-row items-center gap-1 py-0 @container' : 'py-1',
          pending && 'animate-pulse',
          ringed && 'ring-2',
        )}
        style={{ backgroundColor: colors.tint, color: colors.onTint, borderLeftColor: colors.solid, ...ringStyle(ringed, colors) }}
      >
        <span className="flex min-w-0 items-center gap-1 font-semibold">
          {pending && <Spinner className="size-3" />}
          <span className="truncate">{title}</span>
          <RecurringMark
            recurring={event.recurring}
            modified={event.modified}
            label={t(event.modified ? 'event.modified' : 'event.recurring')}
          />
        </span>
        <span className={cn('tabular truncate opacity-90', compact && ['shrink-0', BLOCK_TIME_IF_ROOM])}>
          {compact ? formatShortTime(event.startsAt, prefs) : time}
        </span>
        {size === 'md' && event.location && <span className="truncate opacity-80">{event.location}</span>}
      </button>
      {children}
    </div>
  )
}

/**
 * Handle at the bottom of a timed block to change its end (30-minute steps); `draft`: of the create
 * popover's entry. Gone while the question which events of a series move is open (FR-17).
 */
export function ResizeHandle({ event, disabled, draft }: { event: CalEvent; disabled: boolean; draft?: true }) {
  const { t } = useTranslation()
  const { scope } = useDndState()
  const off = disabled || scope !== null
  const { attributes, listeners, setNodeRef } = useDraggable({
    id: `resize:${event.key}`,
    data: { type: 'resize', event, ...(draft && { draft }) } satisfies DragData,
    disabled: off,
  })
  if (off) return null
  return (
    <button
      ref={setNodeRef}
      type="button"
      {...attributes}
      {...listeners}
      role={undefined}
      tabIndex={-1}
      aria-label={t('event.resize')}
      className="absolute inset-x-1 bottom-0 h-2 cursor-ns-resize rounded-b-md outline-none after:mx-auto after:block after:h-0.5 after:w-6 after:rounded-full after:bg-current after:opacity-0 hover:after:opacity-50"
    />
  )
}
