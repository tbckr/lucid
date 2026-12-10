import { useEffect, useId, useMemo, useRef, useState, type SyntheticEvent } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { DetailClose, DetailContent } from '@/components/events/DetailParts'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { Popover } from '@/components/ui/popover'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Spinner } from '@/components/ui/spinner'
import { useCalendars, useCreateEvent, useCreateTodo, useVisibleCalendars } from '@/hooks/queries'
import { useCalendarColors } from '@/hooks/useCalendarColors'
import { useNow } from '@/hooks/useNow'
import { usePrefs } from '@/hooks/usePrefs'
import { eventFormSchema, formToInput } from '@/lib/eventForm'
import { browserTimeZone } from '@/lib/locale'
import { lastKnownBox, spanBox } from '@/lib/placement'
import {
  chooseCalendar,
  draftOf,
  eventForm,
  previewOf,
  switchDraft,
  taskForm,
  writableFor,
  type CreateKind,
  type CreateWhen,
} from '@/lib/quickCreate'
import { formToTodoInput, taskFormSchema } from '@/lib/taskForm'
import { unreadableNote } from '@/lib/unreadable'
import { useSettings } from '@/stores/settings'
import { useUi, type CreateState } from '@/stores/ui'
import { KindSwitch } from './KindSwitch'
import { QuickWhen } from './QuickWhen'

/** Popover at a click in the calendar that creates an event or a task (FR-09, FR-16). */
export function CreatePopover() {
  const create = useUi((s) => s.create)
  const when = useUi((s) => s.createWhen)
  const openCreate = useUi((s) => s.openCreate)
  if (!create || !when) return null
  return (
    // Modal: a click beside it only closes it, and never reaches the grid underneath. Only the
    // entry's draft there takes the pointer (DraftBlock).
    <Popover
      open
      modal
      onOpenChange={(open) => {
        if (!open) openCreate(null)
      }}
    >
      <CreateForm create={create} when={when} />
    </Popover>
  )
}

/** Its draft in the calendar: a press there moves the entry (FR-10) and keeps the popover open. */
function onDraft(target: EventTarget | null): boolean {
  return target instanceof Element && target.closest('[data-draft]') !== null
}

function CreateForm({ create, when: { event, task } }: { create: CreateState; when: CreateWhen }) {
  const { t } = useTranslation()
  const id = useId()
  const prefs = usePrefs()
  const now = useNow()
  const tz = useMemo(() => browserTimeZone(), [])
  const { data: loaded } = useCalendars()
  const { all, visible } = useVisibleCalendars()
  const taskList = useSettings((s) => s.taskList)
  const colorsOf = useCalendarColors()
  const openCreate = useUi((s) => s.openCreate)
  const openEditor = useUi((s) => s.openEditor)
  const openTaskEditor = useUi((s) => s.openTaskEditor)
  const setCreateWhen = useUi((s) => s.setCreateWhen)
  const setCreatePreview = useUi((s) => s.setCreatePreview)
  const createEvent = useCreateEvent()
  const createTodo = useCreateTodo()
  const titleRef = useRef<HTMLInputElement>(null)
  const closeRef = useRef<HTMLButtonElement>(null)
  const { origin, anchor, span, returnFocus } = create

  const [chosenKind, setKind] = useState<CreateKind>('event')
  const [title, setTitle] = useState('')
  // The entry the click began: a switch of the kind follows its rules, and the editor takes it over.
  const [begun] = useState(() => draftOf(origin, tz))
  const [calendarId, setCalendarId] = useState('')
  const [submitted, setSubmitted] = useState(false)

  const eventCalendars = useMemo(() => writableFor('event', all), [all])
  const taskLists = useMemo(() => writableFor('task', all), [all])
  // Where only one kind can be created, the popover creates that one.
  const kind: CreateKind = eventCalendars.length === 0 && taskLists.length > 0 ? 'task' : chosenKind
  const both = eventCalendars.length > 0 && taskLists.length > 0
  // The chosen calendar while it takes the kind, else the default; follows the list as it loads or changes.
  const calendar = chooseCalendar(kind, { all, visible, taskList, current: calendarId })
  const target = calendar?.id ?? ''
  const colors = colorsOf(target)
  const when = kind === 'event' ? event : task
  const pending = createEvent.isPending || createTodo.isPending

  useEffect(() => {
    setCreatePreview(previewOf(kind, when, target, title, tz))
  }, [kind, when, target, title, tz, setCreatePreview])

  // Point at the slot of the new event in its day column, not at the whole day.
  const measure = useMemo(() => {
    if (!span) return undefined
    const box = lastKnownBox(anchor)
    return () => spanBox(box(), span.startMin, span.endMin)
  }, [anchor, span])

  const values = kind === 'event' ? eventForm(title, target, event) : taskForm(title, task)
  const result = kind === 'event' ? eventFormSchema.safeParse(values) : taskFormSchema.safeParse(values)
  const errorOf = (...paths: string[]) => {
    if (!submitted || result.success) return undefined
    const m = result.error.issues.find((i) => paths.includes(String(i.path[0])))?.message
    return m ? t(m as 'validation.date') : undefined
  }
  const titleError = errorOf('title')
  // An end or due before the start, said once the form was sent.
  const orderError = errorOf('endDate', 'startDate', 'dueDate')
  // What to type where a shown date or time couldn't be read, said at once, not only once the form was sent
  // (FR-09): a line about the dates and one about the times, the date's first, each describing the fields it is
  // about (NFR-27); else the order of the dates.
  const shownDates = kind === 'event' ? [event.startDate, event.endDate] : [task.startDate, task.dueDate]
  const shownTimes = kind === 'event' ? (event.allDay ? [] : [event.startTime, event.endTime]) : [task.startTime, task.dueTime]
  const dateNote = unreadableNote(t, prefs, now, shownDates.map((date) => ({ date })))
  const timeNote = unreadableNote(t, prefs, now, shownTimes.map((time) => ({ time })))
  const lines = (
    [
      ['date', dateNote],
      ['time', timeNote],
      ['order', dateNote || timeNote ? undefined : orderError],
    ] as const
  ).flatMap(([about, text]) => (text ? [{ about, text, id: `${id}-when-${about}-error` }] : []))

  const switchTo = (next: CreateKind) => {
    const switched = switchDraft({ ...begun, event, task }, next)
    setCreateWhen({ event: switched.event, task: switched.task })
    setKind(next)
  }

  const close = () => {
    openCreate(null)
  }

  const submit = (e: SyntheticEvent<HTMLFormElement>) => {
    e.preventDefault()
    // One entry per click: Enter or a script may send the form again while it waits.
    if (pending) return
    setSubmitted(true)
    if (!result.success || !target) return
    if (kind === 'event') {
      createEvent.mutate(
        { calendarId: target, input: formToInput(eventForm(title, target, event), tz) },
        { onSuccess: close },
      )
      return
    }
    createTodo.mutate(
      { calendarId: target, input: formToTodoInput(taskForm(title, task), tz) },
      {
        onSuccess: () => {
          toast.success(t('tasks.created'))
          close()
        },
      },
    )
  }

  const more = () => {
    // The calendar only if the user chose one: the editor chooses by the same rules otherwise.
    const draft = { ...begun, title, calendarId, event, task }
    if (kind === 'event') openEditor({ mode: 'create', draft })
    else openTaskEditor({ mode: 'create', draft })
  }

  // Nothing to create in: say so instead of a form that cannot be sent.
  const none = loaded !== undefined && eventCalendars.length === 0 && taskLists.length === 0

  return (
    <DetailContent
      anchor={anchor}
      measure={measure}
      returnFocus={returnFocus}
      label={kind === 'event' ? t('event.new') : t('tasks.new')}
      initialFocus={() => titleRef.current ?? closeRef.current}
      onInteractOutside={(e) => {
        if (onDraft(e.target)) e.preventDefault()
      }}
    >
      {none ? (
        <div className="grid gap-3 p-4">
          <p className="text-sm">{t('event.noWritableCalendar')}</p>
          <div className="flex justify-end">
            <Button ref={closeRef} size="sm" onClick={close}>
              {t('common.close')}
            </Button>
          </div>
        </div>
      ) : (
        <form onSubmit={submit} noValidate>
          {/* The entry as it will appear in the calendar: its calendar's tint and bar, and a task's round check. */}
          <div
            className="relative grid grid-cols-[1.25rem_1fr] items-start gap-x-3 gap-y-1 border-l-4 pt-3 pr-12 pb-3.5 pl-3 transition-colors duration-200"
            style={{ backgroundColor: colors.tint, color: colors.onTint, borderLeftColor: colors.solid }}
          >
            {both && <KindSwitch kind={kind} onSwitch={switchTo} className="col-start-2 mb-1.5" />}
            {kind === 'task' && (
              <span
                className="col-start-1 mt-[3px] size-6 justify-self-center rounded-full border-2 animate-in duration-150 fade-in zoom-in-50"
                style={{ borderColor: colors.solid }}
                aria-hidden
              />
            )}
            <Label htmlFor={`${id}-title`} className="sr-only">
              {t('event.title')}
            </Label>
            <input
              ref={titleRef}
              id={`${id}-title`}
              value={title}
              onChange={(e) => {
                setTitle(e.target.value)
              }}
              placeholder={t('event.titlePlaceholder')}
              autoComplete="off"
              maxLength={1024}
              className="col-start-2 w-full min-w-0 border-b-2 border-transparent bg-transparent pb-0.5 font-display text-2xl leading-tight font-semibold tracking-tight outline-none placeholder:text-current placeholder:opacity-60 focus-visible:border-current aria-invalid:border-destructive"
              aria-invalid={titleError ? true : undefined}
              aria-describedby={titleError ? `${id}-title-error` : undefined}
            />
            {titleError && (
              <p id={`${id}-title-error`} className="col-start-2 text-sm font-medium text-destructive">
                {titleError}
              </p>
            )}
            <div className="col-start-2 min-w-0">
              <QuickWhen
                kind={kind}
                event={event}
                task={task}
                onEvent={(next) => {
                  setCreateWhen({ event: next })
                }}
                onTask={(next) => {
                  setCreateWhen({ task: next })
                }}
                prefs={prefs}
                now={now}
                timeZone={tz}
                errors={Object.fromEntries(lines.map((l) => [l.about, l.id]))}
              />
            </div>
            {lines.map((l) => (
              <p key={l.about} id={l.id} className="col-start-2 text-sm font-medium text-destructive">
                {l.text}
              </p>
            ))}
            <div className="col-start-2 flex">
              <Label htmlFor={`${id}-calendar`} className="sr-only">
                {kind === 'event' ? t('event.calendar') : t('tasks.list')}
              </Label>
              <Select value={target} onValueChange={setCalendarId}>
                <SelectTrigger
                  id={`${id}-calendar`}
                  className="-ml-2 h-8 w-auto border-transparent bg-transparent px-2 font-medium text-current hover:border-current/25 data-[placeholder]:text-current"
                >
                  <SelectValue placeholder={kind === 'event' ? t('event.chooseCalendar') : t('tasks.chooseList')} />
                </SelectTrigger>
                <SelectContent>
                  {(kind === 'event' ? eventCalendars : taskLists).map((c) => (
                    <SelectItem key={c.id} value={c.id}>
                      <span className="size-2.5 rounded-full" style={{ backgroundColor: colorsOf(c.id).solid }} aria-hidden />
                      {c.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <DetailClose ref={closeRef} onClose={close} />
          </div>

          <div className="flex items-center justify-between gap-2 p-4">
            {/* Hangs like "Delete" in the details popover. */}
            <Button type="button" size="sm" variant="ghost" className="-ml-2.5" onClick={more}>
              {t('create.more')}
            </Button>
            <Button type="submit" size="sm" disabled={pending || !target}>
              {pending && <Spinner />}
              {kind === 'event' ? t('event.createAction') : t('tasks.createAction')}
            </Button>
          </div>
        </form>
      )}
    </DetailContent>
  )
}
