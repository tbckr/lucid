import { act, fireEvent, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Profiler, type ProfilerOnRenderCallback } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { queryKeys } from '@/hooks/queries'
import { useShortcuts } from '@/hooks/useShortcuts'
import { api } from '@/lib/api/client'
import { type Calendar } from '@/lib/api/schemas'
import { type CreateOrigin } from '@/lib/quickCreate'
import { useSettings } from '@/stores/settings'
import { useUi } from '@/stores/ui'
import { apiEvent, bodyOf, calendar, jsonResponse, todo, urlOf } from '@/test/fixtures'
import { renderWithProviders } from '@/test/render'
import { CreatePopover } from './CreatePopover'

const personal = calendar({ id: 'c1', name: 'Personal', supportsTodos: false })
const work = calendar({ id: 'c2', name: 'Work', color: '#22c55e' })
const tasks = calendar({ id: 'c3', name: 'Tasks', color: '#f97316', supportsEvents: false })

// A click on Wednesday, 30 September 2026 at 10:15 in the time grid.
const click: CreateOrigin = {
  start: new Date(2026, 8, 30, 10, 15),
  end: new Date(2026, 8, 30, 11, 15),
  allDay: false,
  granularity: 'time',
  ranged: false,
}

const onShortcut = vi.fn()

function Shortcuts() {
  useShortcuts(onShortcut)
  return null
}

interface Options {
  calendars?: Calendar[]
  /** Answer to the POST that creates the entry. */
  post?: () => Promise<Response>
  /** Hold the calendar list back until `release` is called. */
  later?: boolean
  origin?: CreateOrigin
  /** Profiles the popover's renders. */
  onRender?: ProfilerOnRenderCallback
}

/** Open the popover as a click in a day column (or `origin`) would, and render it. */
async function openPopover({
  calendars = [personal, work, tasks],
  post,
  later = false,
  origin = click,
  onRender,
}: Options = {}) {
  api.setCsrfToken('tok')
  let release: () => void = () => undefined
  const listed = new Promise<void>((resolve) => {
    release = resolve
  })
  const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(async (input, init) => {
    const url = urlOf(input)
    if (url.endsWith('/calendars')) {
      if (later) await listed
      return jsonResponse(200, { calendars })
    }
    if (init?.method === 'POST') {
      if (post) return post()
      return jsonResponse(201, url.endsWith('/todos') ? todo() : apiEvent())
    }
    return jsonResponse(200, {})
  })
  const column = document.createElement('div')
  const slot = document.createElement('button')
  column.append(slot)
  document.body.append(column)
  act(() => {
    useUi.getState().openCreate({ origin, anchor: column, span: { startMin: 615, endMin: 675 }, returnFocus: slot })
  })
  const { queryClient } = renderWithProviders(
    <>
      {onRender ? (
        <Profiler id="create" onRender={onRender}>
          <CreatePopover />
        </Profiler>
      ) : (
        <CreatePopover />
      )}
      <Shortcuts />
    </>,
  )
  if (!later) {
    await waitFor(() => {
      expect(queryClient.getQueryData(queryKeys.calendars)).toBeDefined()
    })
  }
  return { fetch, slot, release, dialog: await screen.findByRole('dialog') }
}

/**
 * An option of the open list. Each picker also keeps a hidden native select
 * with the same options, so a search of the whole page is slow and ambiguous.
 */
function option(name: string) {
  return within(screen.getByRole('listbox')).getByRole('option', { name })
}

/** The request the popover sent to create the entry. */
async function posted(fetch: Awaited<ReturnType<typeof openPopover>>['fetch']) {
  await waitFor(() => {
    expect(fetch.mock.calls.some(([, init]) => init?.method === 'POST')).toBe(true)
  })
  const [input, init] = fetch.mock.calls.find(([, i]) => i?.method === 'POST')!
  return { url: urlOf(input), body: bodyOf(init) }
}

describe('CreatePopover', () => {
  afterEach(() => {
    act(() => {
      useUi.getState().openCreate(null)
      useUi.getState().openEditor(null)
      useUi.getState().openTaskEditor(null)
    })
    useSettings.setState({ taskList: '' })
    onShortcut.mockClear()
    vi.restoreAllMocks()
    document.body.replaceChildren()
  })

  it('focuses the title and creates the event on Enter', async () => {
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover()
    expect(dialog).toHaveAccessibleName('New event')
    expect(within(dialog).getByPlaceholderText('Add a title')).toHaveFocus()

    await user.keyboard('Review{Enter}')
    const { url, body } = await posted(fetch)
    expect(url).toMatch(/\/calendars\/c1\/events$/)
    expect(body).toMatchObject({ title: 'Review', start: '2026-09-30T08:15:00.000Z', end: '2026-09-30T09:15:00.000Z', allDay: false })
    await waitFor(() => {
      expect(useUi.getState().create).toBeNull()
    })
  })

  it('switches to a task due at the clicked time, keeping the title', async () => {
    useSettings.setState({ taskList: 'stable-c3' })
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover()
    await user.keyboard('Call')
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))

    expect(dialog).toHaveAccessibleName('New task')
    expect(within(dialog).getByPlaceholderText('Add a title')).toHaveValue('Call')
    expect(within(dialog).getByText('Due')).toBeInTheDocument()
    expect(within(dialog).getByRole('combobox', { name: 'Due time' })).toHaveValue('10:15 AM')
    expect(within(dialog).getByRole('combobox', { name: 'Task list' })).toHaveTextContent('Tasks')

    await user.click(within(dialog).getByRole('button', { name: 'Create task' }))
    const { url, body } = await posted(fetch)
    expect(url).toMatch(/\/calendars\/c3\/todos$/)
    expect(body).toMatchObject({
      title: 'Call',
      start: null,
      due: '2026-09-30T08:15:00.000Z',
      dueAllDay: false,
      priority: 0,
      checklist: [],
      status: 'NEEDS-ACTION',
    })
  })

  it('keeps a calendar that takes both kinds', async () => {
    useSettings.setState({ taskList: 'stable-c3' })
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    await user.click(within(dialog).getByRole('combobox', { name: 'Calendar' }))
    await user.click(option('Work'))
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    expect(within(dialog).getByRole('combobox', { name: 'Task list' })).toHaveTextContent('Work')
  })

  it('draws a faint calendar color raised in the picker, as the grid does (FR-06)', async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover({ calendars: [personal, calendar({ id: 'c4', name: 'Paper', color: '#ffffff' })] })
    await user.click(within(dialog).getByRole('combobox', { name: 'Calendar' }))
    expect(option('Paper').querySelector('span.size-2\\.5')).toHaveStyle({ backgroundColor: '#cccccc' })
  })

  it('asks for a title before creating a task', async () => {
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover()
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    await user.click(within(dialog).getByRole('button', { name: 'Create task' }))
    expect(await within(dialog).findByText('Enter a title.')).toBeInTheDocument()
    expect(fetch.mock.calls.some(([, init]) => init?.method === 'POST')).toBe(false)
  })

  it('creates once when Enter is pressed twice', async () => {
    const user = userEvent.setup()
    const { fetch } = await openPopover({ post: () => new Promise<Response>(() => undefined) })
    await user.keyboard('X{Enter}{Enter}')
    await posted(fetch)
    expect(fetch.mock.calls.filter(([, init]) => init?.method === 'POST')).toHaveLength(1)
  })

  it('creates once however the form is sent again while it waits', async () => {
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover({ post: () => new Promise<Response>(() => undefined) })
    await user.keyboard('X{Enter}')
    await posted(fetch)
    // A second submission that no disabled button holds back.
    await act(async () => {
      dialog.querySelector('form')!.requestSubmit()
      // The mutation calls fetch asynchronously.
      await new Promise((resolve) => setTimeout(resolve, 50))
    })
    expect(fetch.mock.calls.filter(([, init]) => init?.method === 'POST')).toHaveLength(1)
  })

  it('leaves shortcut letters to the title', async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    await user.keyboard('dmt')
    expect(within(dialog).getByPlaceholderText('Add a title')).toHaveValue('dmt')
    expect(onShortcut).not.toHaveBeenCalled()
  })

  it('removes the due time of a new task with its ✕', async () => {
    useSettings.setState({ taskList: 'stable-c3' })
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover()
    await user.keyboard('Call')
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    await user.click(within(dialog).getByRole('button', { name: 'Remove due time' }))
    expect(within(dialog).getByRole('combobox', { name: 'Due time' })).toHaveValue('')

    await user.click(within(dialog).getByRole('button', { name: 'Create task' }))
    const { body } = await posted(fetch)
    expect(body).toMatchObject({ title: 'Call', due: '2026-09-30T00:00:00.000Z', dueAllDay: true })
  })

  it('says that a start summer time skips is saved an hour later, for an event and a task', async () => {
    const user = userEvent.setup()
    // 01:00 on 29 March 2026, the night Berlin skips 02:00 to 03:00.
    const origin = { ...click, start: new Date(2026, 2, 29, 1), end: new Date(2026, 2, 29, 3) }
    const { dialog } = await openPopover({ origin })
    await user.click(within(dialog).getByRole('combobox', { name: 'Start time' }))
    await user.keyboard('2:30{Enter}')
    const note = "Clocks go forward on this day: 2:30 AM doesn't exist and is saved as 3:30 AM."
    expect(within(dialog).getByRole('combobox', { name: 'Start time' })).toHaveAccessibleDescription(note)

    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    expect(within(dialog).getByRole('combobox', { name: 'Due time' })).toHaveAccessibleDescription(note)
  })

  it('says at once what to type for an unreadable time', async () => {
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover()
    await user.keyboard('Review')
    const end = within(dialog).getByRole('combobox', { name: 'End time' })
    await user.click(end)
    await user.keyboard('11:7')
    await user.tab()
    // Without a submit first.
    const note = 'Enter a time like 9:40 AM.'
    expect(within(dialog).getByText(note)).toBeInTheDocument()
    expect(end).toHaveAttribute('aria-invalid', 'true')
    expect(end).toHaveAccessibleDescription(note)
    // The start time isn't the one in question.
    expect(within(dialog).getByRole('combobox', { name: 'Start time' })).not.toHaveAttribute('aria-invalid')

    await user.click(within(dialog).getByRole('button', { name: 'Create event' }))
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
    expect(fetch.mock.calls.some(([, init]) => init?.method === 'POST')).toBe(false)

    await user.click(end)
    await user.keyboard('11:45{Enter}')
    expect(within(dialog).queryByText(note)).toBeNull()
  })

  // Create leaves the field, which reads what was typed there: no Enter and no Tab first (FR-09).
  it('creates the event at a time typed right before Create is clicked', async () => {
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover()
    await user.keyboard('Review')
    await user.click(within(dialog).getByRole('combobox', { name: 'Start time' }))
    await user.keyboard('940')
    await user.click(within(dialog).getByRole('button', { name: 'Create event' }))
    // 9:40 to 10:40 in Berlin: the hour it lasted.
    expect((await posted(fetch)).body).toMatchObject({
      title: 'Review',
      start: '2026-09-30T07:40:00.000Z',
      end: '2026-09-30T08:40:00.000Z',
      allDay: false,
    })
  })

  it('Escape in a time field restores it and keeps the popover open; a second one closes it', async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    const start = within(dialog).getByRole('combobox', { name: 'Start time' })
    await user.click(start)
    await user.keyboard('5')
    await user.keyboard('{Escape}')
    expect(start).toHaveValue('10:15 AM')
    expect(start).toHaveFocus()
    expect(useUi.getState().create).not.toBeNull()
    await user.keyboard('{Escape}')
    expect(useUi.getState().create).toBeNull()
  })

  it('hands the values to the event editor', async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    await user.keyboard('Review')
    await user.click(within(dialog).getByRole('button', { name: 'More options' }))
    // No calendar was chosen: the editor chooses by the same rules.
    expect(useUi.getState().editor).toMatchObject({
      mode: 'create',
      draft: {
        title: 'Review',
        calendarId: '',
        event: { allDay: false, startDate: '2026-09-30', startTime: '10:15', endDate: '2026-09-30', endTime: '11:15' },
      },
    })
    expect(useUi.getState().create).toBeNull()
  })

  it('hands the values to the task editor', async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    await user.keyboard('Call')
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    await user.click(within(dialog).getByRole('button', { name: 'More options' }))
    expect(useUi.getState().taskEditor).toMatchObject({
      mode: 'create',
      draft: { title: 'Call', calendarId: '', task: { startDate: '', startTime: '', dueDate: '2026-09-30', dueTime: '10:15' } },
    })
    expect(useUi.getState().create).toBeNull()
  })

  it('closes on Escape and returns focus to the clicked slot', async () => {
    const user = userEvent.setup()
    const { slot } = await openPopover()
    await user.keyboard('{Escape}')
    expect(useUi.getState().create).toBeNull()
    await waitFor(() => {
      expect(slot).toHaveFocus()
    })
  })

  it('writes the preview the views draw', async () => {
    useSettings.setState({ taskList: 'stable-c3' })
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    await user.keyboard('Rev')
    expect(useUi.getState().createPreview).toMatchObject({
      kind: 'event',
      calendarId: 'c1',
      title: 'Rev',
      startsAt: click.start,
      endsAt: click.end,
      allDay: false,
    })
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    expect(useUi.getState().createPreview).toMatchObject({ kind: 'task', calendarId: 'c3', startsAt: click.start, point: true })
  })

  it('creates the event where a drag of its draft put it, and points at it there', async () => {
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover()
    const thursday = document.createElement('div')
    document.body.append(thursday)
    const measured = vi.spyOn(thursday, 'getBoundingClientRect')
    // What CalendarDnd sets on a drop of the draft in Thursday's column at 2 PM.
    act(() => {
      useUi.getState().setCreateWhen(
        { event: { allDay: false, startDate: '2026-10-01', startTime: '14:00', endDate: '2026-10-01', endTime: '15:30' } },
        { anchor: thursday, span: { startMin: 840, endMin: 930 } },
      )
    })
    expect(within(dialog).getByRole('combobox', { name: 'Start' })).toHaveDisplayValue(/^Thu, Oct 1/)
    expect(within(dialog).getByRole('combobox', { name: 'Start time' })).toHaveValue('2:00 PM')
    expect(within(dialog).getByRole('combobox', { name: 'End time' })).toHaveValue('3:30 PM')
    await waitFor(() => {
      expect(measured).toHaveBeenCalled()
    })

    await user.keyboard('Review{Enter}')
    const { body } = await posted(fetch)
    expect(body).toMatchObject({ start: '2026-10-01T12:00:00.000Z', end: '2026-10-01T13:30:00.000Z' })
  })

  it('stays open on a click on its draft, and closes on one beside it', async () => {
    await openPopover()
    const draft = document.createElement('div')
    draft.dataset.draft = ''
    document.body.append(draft)
    // Radix listens for presses beside it only from a timer queued at the opening, and closes on their click.
    await act(() => new Promise((resolve) => setTimeout(resolve)))
    const press = (target: Element) => {
      fireEvent.pointerDown(target)
      fireEvent.click(target)
    }
    press(draft)
    expect(useUi.getState().create).not.toBeNull()
    press(document.body)
    expect(useUi.getState().create).toBeNull()
  })

  it('has no switch when only events can be created', async () => {
    const { dialog } = await openPopover({ calendars: [personal] })
    expect(within(dialog).queryByRole('group', { name: 'Type' })).toBeNull()
    expect(dialog).toHaveAccessibleName('New event')
  })

  it('creates a task when only task lists take new entries', async () => {
    const { dialog } = await openPopover({ calendars: [tasks] })
    await waitFor(() => {
      expect(dialog).toHaveAccessibleName('New task')
    })
    expect(within(dialog).queryByRole('group', { name: 'Type' })).toBeNull()
  })

  it('says so when no calendar takes new entries', async () => {
    const { dialog } = await openPopover({ calendars: [calendar({ readOnly: true })] })
    expect(await within(dialog).findByText('None of your calendars accept new events.')).toBeInTheDocument()
  })

  it('picks the calendar once the calendars have loaded', async () => {
    const { dialog, release } = await openPopover({ later: true })
    expect(within(dialog).queryByText('None of your calendars accept new events.')).toBeNull()
    act(() => {
      release()
    })
    await waitFor(() => {
      expect(within(dialog).getByRole('combobox', { name: 'Calendar' })).toHaveTextContent('Personal')
    })
  })

  it('stays open with the input when creating fails', async () => {
    const user = userEvent.setup()
    const { fetch, dialog } = await openPopover({
      post: () => Promise.resolve(jsonResponse(500, { error: { code: 'internal', message: 'x' } })),
    })
    await user.keyboard('Review{Enter}')
    await posted(fetch)
    await waitFor(() => {
      expect(within(dialog).getByRole('button', { name: 'Create event' })).toBeEnabled()
    })
    expect(useUi.getState().create).not.toBeNull()
    expect(within(dialog).getByPlaceholderText('Add a title')).toHaveValue('Review')
  })

  it('closes when the view or date changes', async () => {
    await openPopover()
    act(() => {
      useUi.getState().setView('week')
    })
    expect(useUi.getState().create).toBeNull()
  })
  it('keeps a time set after a click in a month cell when switching to a task', async () => {
    useSettings.setState({ taskList: 'stable-c3' })
    const user = userEvent.setup()
    const month: CreateOrigin = {
      start: new Date(2026, 8, 30, 9),
      end: new Date(2026, 8, 30, 10),
      allDay: false,
      granularity: 'day',
      ranged: false,
    }
    const { dialog } = await openPopover({ origin: month })
    await user.click(within(dialog).getByRole('combobox', { name: 'Start time' }))
    await user.keyboard('2pm{Enter}')
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    expect(within(dialog).getByRole('combobox', { name: 'Due time' })).toHaveValue('2:00 PM')
  })
  it('shows the end date of an event that runs past midnight, and keeps it while it is edited', async () => {
    const user = userEvent.setup()
    const late = { ...click, start: new Date(2026, 8, 30, 23, 30), end: new Date(2026, 9, 1, 0, 30) }
    const { dialog } = await openPopover({ origin: late })
    const end = within(dialog).getByRole('combobox', { name: 'End' })
    expect(end).toHaveDisplayValue(/^Thu, Oct 1/)
    await user.click(end)
    await user.click(within(screen.getByRole('dialog', { name: 'End date' })).getByRole('button', { name: /September 30th/ }))
    // Back on the start's day: the field stays where the focus is, with the day picked.
    const same = within(dialog).getByRole('combobox', { name: 'End' })
    expect(same).toHaveValue('9/30/2026')
    await waitFor(() => {
      expect(same).toHaveFocus()
    })
    await user.tab()
    expect(same).toHaveDisplayValue(/^Wed, Sep 30/)
  })
  it('says at once what to type for an unreadable date, about the date alone', async () => {
    const user = userEvent.setup()
    const late = { ...click, start: new Date(2026, 8, 30, 23, 30), end: new Date(2026, 9, 1, 0, 30) }
    const { fetch, dialog } = await openPopover({ origin: late })
    await user.keyboard('Review')
    const end = within(dialog).getByRole('combobox', { name: 'End' })
    await user.click(end)
    await user.keyboard('10/x')
    await user.tab()
    const note = /^Enter a date like \d+\/\d+\/\d{4}\.$/
    expect(within(dialog).getByText(note)).toBeInTheDocument()
    expect(end).toHaveAttribute('aria-invalid', 'true')
    expect(end).toHaveAccessibleDescription(note)
    // The end time beside it is fine: not marked, and not described by a note on the date.
    const endTime = within(dialog).getByRole('combobox', { name: 'End time' })
    expect(endTime).not.toHaveAttribute('aria-invalid')
    expect(endTime).toHaveAccessibleDescription('')

    await user.click(within(dialog).getByRole('button', { name: 'Create event' }))
    await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
    expect(fetch.mock.calls.some(([, init]) => init?.method === 'POST')).toBe(false)
  })
  it("doesn't describe the end date by a note on a time", async () => {
    const user = userEvent.setup()
    const late = { ...click, start: new Date(2026, 8, 30, 23, 30), end: new Date(2026, 9, 1, 0, 30) }
    const { dialog } = await openPopover({ origin: late })
    const endTime = within(dialog).getByRole('combobox', { name: 'End time' })
    await user.click(endTime)
    await user.keyboard('11:7')
    await user.tab()
    const note = 'Enter a time like 9:40 AM.'
    expect(within(dialog).getByText(note)).toBeInTheDocument()
    expect(endTime).toHaveAccessibleDescription(note)
    const end = within(dialog).getByRole('combobox', { name: 'End' })
    expect(end).not.toHaveAttribute('aria-invalid')
    expect(end).toHaveAccessibleDescription('')
  })
  // Each field that can't be read is described by a line about itself, the date's first (FR-09, NFR-27).
  it('says what to type for a start date and time that both cannot be read, each on its own line', async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    const date = within(dialog).getByRole('combobox', { name: 'Start' })
    const time = within(dialog).getByRole('combobox', { name: 'Start time' })
    await user.click(date)
    await user.keyboard('9/x')
    await user.tab()
    await user.click(time)
    await user.keyboard('9:4x')
    await user.tab()
    const dateNote = /^Enter a date like \d+\/\d+\/\d{4}\.$/
    const timeNote = 'Enter a time like 9:40 AM.'
    expect(date).toHaveAttribute('aria-invalid', 'true')
    expect(date).toHaveAccessibleDescription(dateNote)
    expect(time).toHaveAttribute('aria-invalid', 'true')
    expect(time).toHaveAccessibleDescription(timeNote)
    const notes = within(dialog).getAllByText(/^Enter a (date|time) like/).map((n) => n.textContent)
    expect(notes).toEqual([expect.stringMatching(dateNote), timeNote])
  })

  it('keeps the length when an unreadable start is corrected', async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    const start = within(dialog).getByRole('combobox', { name: 'Start time' })
    const end = within(dialog).getByRole('combobox', { name: 'End time' })
    await user.click(start)
    await user.keyboard('9:4x')
    await user.tab()
    // The end stays while the start can't be read.
    expect(end).toHaveValue('11:15 AM')
    await user.click(start)
    await user.keyboard('940')
    await user.tab()
    // The hour the event lasted before the unreadable step.
    expect(end).toHaveValue('10:40 AM')
  })
  it("keeps a task's due as typed when its start moves while the due can't be read", async () => {
    const user = userEvent.setup()
    // Dragged over Wednesday, 30 September, 10:15 to 11:15: a task from start to due.
    const { dialog } = await openPopover({ origin: { ...click, ranged: true } })
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    const dueTime = within(dialog).getByRole('combobox', { name: 'Due time' })
    await user.click(dueTime)
    await user.keyboard('11:x{Enter}')
    const startTime = within(dialog).getByRole('combobox', { name: 'Start time' })
    await user.click(startTime)
    await user.keyboard('10:45{Enter}')
    expect(startTime).toHaveValue('10:45 AM')
    expect(dueTime).toHaveValue('11:x')
    expect(within(dialog).getByText('Enter a time like 9:40 AM.')).toBeInTheDocument()
  })
  it("keeps a task's span when its unreadable start date is corrected", async () => {
    const user = userEvent.setup()
    // Dragged over Wednesday, 30 September, 10:15 to 11:15: a task from start to due.
    const { fetch, dialog } = await openPopover({ origin: { ...click, ranged: true } })
    await user.keyboard('Call')
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    const date = within(dialog).getByRole('combobox', { name: 'Date' })
    await user.click(date)
    await user.keyboard('9/x')
    await user.tab()
    expect(within(dialog).getByRole('combobox', { name: 'Due time' })).toHaveValue('11:15 AM')
    await user.click(date)
    await user.keyboard('10/2/2026')
    await user.tab()
    // Due two days later too, at the same time: on the start's day, so one date says both.
    expect(within(dialog).queryByRole('combobox', { name: 'Due' })).not.toBeInTheDocument()
    expect(within(dialog).getByRole('combobox', { name: 'Due time' })).toHaveValue('11:15 AM')
    await user.click(within(dialog).getByRole('button', { name: 'Create task' }))
    const { body } = await posted(fetch)
    expect(body).toMatchObject({ start: '2026-10-02T08:15:00.000Z', due: '2026-10-02T09:15:00.000Z' })
  })
  it("shows no end date of its own while the start date can't be read", async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    const start = within(dialog).getByRole('combobox', { name: 'Start' })
    await user.click(start)
    await user.keyboard('9/x')
    await user.tab()
    expect(within(dialog).getByText(/^Enter a date like/)).toBeInTheDocument()
    expect(within(dialog).queryByRole('combobox', { name: 'End' })).not.toBeInTheDocument()
    // Corrected, the end moves along to the start's day: the sentence keeps one date.
    await user.click(start)
    await user.keyboard('10/2/2026')
    await user.tab()
    expect(within(dialog).queryByRole('combobox', { name: 'End' })).not.toBeInTheDocument()
    expect(within(dialog).getByRole('combobox', { name: 'End time' })).toHaveValue('11:15 AM')
  })
  // A start time changed before the switch to a task: the month-cell test above.
  it('keeps a changed due time when switching back to an event', async () => {
    const user = userEvent.setup()
    const { dialog } = await openPopover()
    await user.click(within(dialog).getByRole('radio', { name: 'Task' }))
    await user.click(within(dialog).getByRole('combobox', { name: 'Due time' }))
    await user.keyboard('16{Enter}')
    // Back as an event: at the task's time, with the event's length.
    await user.click(within(dialog).getByRole('radio', { name: 'Event' }))
    expect(within(dialog).getByRole('combobox', { name: 'Start time' })).toHaveValue('4:00 PM')
    expect(within(dialog).getByRole('combobox', { name: 'End time' })).toHaveValue('5:00 PM')
  })
  it('renders once per keystroke of the title', async () => {
    const onRender = vi.fn<ProfilerOnRenderCallback>()
    const user = userEvent.setup()
    await openPopover({ onRender })
    await user.keyboard('R')
    onRender.mockClear()
    // Writing the preview for the views must not render the popover a second time.
    await user.keyboard('e')
    expect(onRender).toHaveBeenCalledTimes(1)
  })
})
