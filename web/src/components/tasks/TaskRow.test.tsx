import { act, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { queryKeys, useCachedTodo } from '@/hooks/queries'
import { api } from '@/lib/api/client'
import { type Todo } from '@/lib/api/schemas'
import { eventColors } from '@/lib/color'
import { defaultSettings, useSettings } from '@/stores/settings'
import { useUi } from '@/stores/ui'
import { bodyOf, calendar, jsonResponse, todo, urlOf } from '@/test/fixtures'
import { renderWithProviders } from '@/test/render'
import { PriorityChip, TaskRow } from './TaskRow'

/** The colors of a task without a color of its own, in a blue calendar (FR-06). */
const colors = eventColors(calendar().color, false)

/** Answers each PUT with the task as sent and the next ETag; returns the fetch spy. */
function serve(t: Todo) {
  api.setCsrfToken('tok')
  let etag = Number(JSON.parse(t.etag))
  return vi.spyOn(globalThis, 'fetch').mockImplementation((_input, init) => {
    etag += 1
    return Promise.resolve(jsonResponse(200, { ...t, ...bodyOf(init), etag: `"${etag}"` }))
  })
}

/** The row as the task list shows it: the task as the cache holds it. */
function Cached({ todo: t }: { todo: Todo }) {
  return <TaskRow todo={useCachedTodo(t)} calendar={calendar()} colors={colors} />
}

describe('TaskRow', () => {
  afterEach(() => {
    useSettings.setState(defaultSettings)
    useUi.getState().openTaskEditor(null)
  })

  describe('title', () => {
    const t = todo({ id: 'x', title: 'Oat milk', etag: '"5"' })

    it('saves a new title on Enter and keeps the focus', async () => {
      const fetch = serve(t)
      const user = userEvent.setup()
      renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
      const field = screen.getByRole('textbox', { name: 'Title' })
      expect(field).toHaveValue('Oat milk')
      await user.click(field)
      await user.type(field, ', 2 l{Enter}')
      await waitFor(() => {
        expect(fetch).toHaveBeenCalledTimes(1)
      })
      const [url, init] = fetch.mock.calls[0]!
      expect(urlOf(url)).toBe('/api/v1/todos/x')
      expect((init?.headers as Record<string, string>)['If-Match']).toBe('"5"')
      expect(bodyOf(init)).toMatchObject({ title: 'Oat milk, 2 l' })
      expect(field).toHaveValue('Oat milk, 2 l')
      expect(field).toHaveFocus()
    })

    it('saves a new title when the field is left', async () => {
      const fetch = serve(t)
      const user = userEvent.setup()
      renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
      await user.type(screen.getByRole('textbox', { name: 'Title' }), '!')
      await user.tab()
      await waitFor(() => {
        expect(fetch).toHaveBeenCalledTimes(1)
      })
      expect(bodyOf(fetch.mock.calls[0]![1])).toMatchObject({ title: 'Oat milk!' })
    })

    it('restores the title on Escape without saving', async () => {
      const fetch = serve(t)
      const user = userEvent.setup()
      renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
      const field = screen.getByRole('textbox', { name: 'Title' })
      await user.type(field, '!{Escape}')
      expect(field).toHaveValue('Oat milk')
      await user.tab()
      expect(fetch).not.toHaveBeenCalled()
    })

    it('restores the title when it is left empty', async () => {
      const fetch = serve(t)
      const user = userEvent.setup()
      renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
      const field = screen.getByRole('textbox', { name: 'Title' })
      await user.clear(field)
      await user.tab()
      expect(field).toHaveValue('Oat milk')
      expect(fetch).not.toHaveBeenCalled()
    })

    it('turns pasted line breaks into spaces', async () => {
      serve(t)
      const user = userEvent.setup()
      renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
      const field = screen.getByRole('textbox', { name: 'Title' })
      await user.clear(field)
      await user.paste('Oat milk\n2 l')
      expect(field).toHaveValue('Oat milk 2 l')
    })

    it('is text in a read-only list, and opens the editor', async () => {
      const user = userEvent.setup()
      renderWithProviders(<TaskRow todo={t} calendar={calendar({ readOnly: true })} colors={colors} />)
      expect(screen.queryByRole('textbox')).toBeNull()
      await user.click(screen.getByRole('button', { name: /Oat milk/ }))
      expect(useUi.getState().taskEditor).toEqual({ mode: 'edit', todo: t })
    })
  })

  describe('delete', () => {
    const done = todo({ id: 'x', title: 'Oat milk', etag: '"5"', status: 'COMPLETED' })

    /** Answers each DELETE; returns the fetch spy. */
    function serveDelete() {
      api.setCsrfToken('tok')
      return vi.spyOn(globalThis, 'fetch').mockImplementation(() => Promise.resolve(new Response(null, { status: 204 })))
    }

    it('deletes a completed task after asking', async () => {
      const fetch = serveDelete()
      const user = userEvent.setup()
      renderWithProviders(<TaskRow todo={done} calendar={calendar()} colors={colors} />)
      // In place of the due date, which a done task no longer needs.
      expect(screen.queryByRole('button', { name: 'Change due date: Oat milk' })).toBeNull()
      await user.click(screen.getByRole('button', { name: 'Delete task: Oat milk' }))
      const ask = screen.getByRole('alertdialog', { name: 'Delete this task?' })
      expect(within(ask).getByRole('button', { name: 'Cancel' })).toHaveFocus()
      expect(fetch).not.toHaveBeenCalled()

      await user.click(within(ask).getByRole('button', { name: 'Delete task' }))
      await waitFor(() => {
        expect(fetch).toHaveBeenCalledTimes(1)
      })
      const [url, init] = fetch.mock.calls[0]!
      expect(urlOf(url)).toBe('/api/v1/todos/x')
      expect(init?.method).toBe('DELETE')
      expect((init?.headers as Record<string, string>)['If-Match']).toBe('"5"')
    })

    it('keeps the task when the question is cancelled', async () => {
      const fetch = serveDelete()
      const user = userEvent.setup()
      renderWithProviders(<TaskRow todo={done} calendar={calendar()} colors={colors} />)
      const trash = screen.getByRole('button', { name: 'Delete task: Oat milk' })
      await user.click(trash)
      await user.click(screen.getByRole('button', { name: 'Cancel' }))
      expect(screen.queryByRole('alertdialog')).toBeNull()
      expect(trash).toHaveFocus()
      expect(fetch).not.toHaveBeenCalled()
    })

    it('is not offered for an open task', () => {
      renderWithProviders(<TaskRow todo={todo({ title: 'Oat milk' })} calendar={calendar()} colors={colors} />)
      expect(screen.queryByRole('button', { name: 'Delete task: Oat milk' })).toBeNull()
    })

    it('is not offered in a read-only list', () => {
      renderWithProviders(<TaskRow todo={done} calendar={calendar({ readOnly: true })} colors={colors} />)
      expect(screen.queryByRole('button', { name: 'Delete task: Oat milk' })).toBeNull()
    })
  })

  describe('colors (FR-06)', () => {
    const teal = eventColors('#008080', false)

    it('rings the check in the color it is given, not the calendar\'s', () => {
      renderWithProviders(<TaskRow todo={todo({ title: 'Oat milk', color: '#008080' })} calendar={calendar()} colors={teal} />)
      const check = screen.getByRole('checkbox')
      expect(check).toHaveStyle({ borderColor: '#008080' })
      expect(check.style.backgroundColor).toBe('transparent')
    })

    it('fills a done task\'s check with the color and draws the tick readable on it', () => {
      const done = todo({ title: 'Oat milk', status: 'COMPLETED', color: '#008080' })
      renderWithProviders(<TaskRow todo={done} calendar={calendar()} colors={teal} />)
      const check = screen.getByRole('checkbox')
      expect(check).toHaveStyle({ borderColor: '#008080', backgroundColor: '#008080' })
      expect(check.querySelector('svg')).toHaveStyle({ color: teal.onSolid })
    })

    it('draws a faint color raised, as in the calendar', () => {
      renderWithProviders(<TaskRow todo={todo({ title: 'Oat milk' })} calendar={calendar()} colors={eventColors('#ffffff', false)} />)
      expect(screen.getByRole('checkbox')).toHaveStyle({ borderColor: '#cccccc' })
    })
  })

  it('opens the editor from its button', async () => {
    const t = todo({ title: 'Oat milk' })
    const user = userEvent.setup()
    renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
    await user.click(screen.getByRole('button', { name: 'Edit task: Oat milk' }))
    expect(useUi.getState().taskEditor).toEqual({ mode: 'edit', todo: t })
  })

  it('moves the due date from its picker', async () => {
    const t = todo({ title: 'Oat milk', due: '2020-01-10T00:00:00Z', dueAllDay: true })
    const fetch = serve(t)
    const user = userEvent.setup()
    renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
    await user.click(screen.getByRole('button', { name: 'Change due date: Oat milk' }))
    await user.click(screen.getByRole('button', { name: /^Tomorrow / }))
    await waitFor(() => {
      expect(fetch).toHaveBeenCalledTimes(1)
    })
    expect(bodyOf(fetch.mock.calls[0]![1])).toMatchObject({ title: 'Oat milk', dueAllDay: true })
  })

  it('completes a task right after renaming it, with the ETag the rename got', async () => {
    api.setCsrfToken('tok')
    const answers: ((r: Response) => void)[] = []
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(
      () =>
        new Promise<Response>((resolve) => {
          answers.push(resolve)
        }),
    )
    const t = todo({ id: 'x', calendarId: 'c1', title: 'Oat milk', etag: '"5"' })
    const user = userEvent.setup()
    const { queryClient } = renderWithProviders(<Cached todo={t} />)
    act(() => {
      queryClient.setQueryData(queryKeys.todos('c1'), { todos: [t], corrupted: [] })
    })

    await user.type(screen.getByRole('textbox', { name: 'Title' }), ', 2 l')
    await user.tab()
    // Checked while the rename is still on its way.
    await user.click(await screen.findByRole('checkbox', { name: 'Completed: Oat milk, 2 l' }))
    expect(answers).toHaveLength(1)
    answers[0]?.(jsonResponse(200, { ...t, title: 'Oat milk, 2 l', etag: '"6"' }))

    await waitFor(() => {
      expect(answers).toHaveLength(2)
    })
    const [, init] = fetch.mock.calls[1]!
    expect((init?.headers as Record<string, string>)['If-Match']).toBe('"6"')
    expect(bodyOf(init)).toMatchObject({ title: 'Oat milk, 2 l', status: 'COMPLETED' })
    answers[1]?.(jsonResponse(200, { ...t, title: 'Oat milk, 2 l', status: 'COMPLETED', etag: '"7"' }))
  })

  it('toggles completion optimistically and sends If-Match', async () => {
    api.setCsrfToken('tok')
    let resolve: (r: Response) => void = () => undefined
    const fetch = vi.spyOn(globalThis, 'fetch').mockImplementation(
      () =>
        new Promise<Response>((r) => {
          resolve = r
        }),
    )
    const t = todo({ id: 'x', title: 'Oat milk', etag: '"5"' })
    const user = userEvent.setup()
    renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
    const box = screen.getByRole('checkbox', { name: /Oat milk/ })
    expect(box).toHaveAttribute('aria-checked', 'false')
    await user.click(box)
    // Optimistic: checked before the server answered.
    await waitFor(() => {
      expect(box).toHaveAttribute('aria-checked', 'true')
    })
    const [url, init] = fetch.mock.calls[0]!
    expect(urlOf(url)).toBe('/api/v1/todos/x')
    expect((init?.headers as Record<string, string>)['If-Match']).toBe('"5"')
    expect(bodyOf(init).status).toBe('COMPLETED')
    resolve(jsonResponse(200, { ...t, status: 'COMPLETED', etag: '"6"' }))
  })

  it('shows due date, priority and checklist progress', () => {
    renderWithProviders(
      <TaskRow
        todo={todo({ priority: 1, checklist: [{ text: 'a', done: true }, { text: 'b', done: false }] })}
        calendar={calendar({ readOnly: true })}
        colors={colors}
      />,
    )
    expect(screen.getByText('High')).toBeInTheDocument()
    expect(screen.getByLabelText('1 of 2 checklist items done')).toBeInTheDocument()
    expect(screen.getByRole('checkbox')).toBeDisabled()
  })

  it('shows only the time when a heading names the day', () => {
    useSettings.setState({ timeFormat: '24h' })
    renderWithProviders(<TaskRow todo={todo({ due: '2026-09-25T15:30:00Z' })} calendar={calendar()} colors={colors} timeOnly />)
    expect(screen.getByText('17:30')).toBeInTheDocument()
  })

  it('renders nothing for no priority', () => {
    const { container } = renderWithProviders(<PriorityChip priority={0} />)
    expect(container).toBeEmptyDOMElement()
  })

  describe('recurring series (FR-17)', () => {
    it('names its rule in the meta line', () => {
      renderWithProviders(
        <TaskRow
          todo={todo({ title: 'Water the flowers', rrule: 'FREQ=WEEKLY;BYDAY=MO,TH', recurring: true, due: '2026-10-08T00:00:00Z', dueAllDay: true })}
          calendar={calendar()}
          colors={colors}
        />,
      )
      expect(screen.getByRole('img', { name: 'Every week on Monday and Thursday' })).toBeInTheDocument()
    })

    it('marks a task detached from its series', () => {
      renderWithProviders(<TaskRow todo={todo({ title: 'Water the roses', detachedFrom: 'u-series' })} calendar={calendar()} colors={colors} />)
      const mark = screen.getByRole('img', { name: 'Detached from its series' })
      // The repeat glyph with the dot of an occurrence changed on its own.
      expect(mark).toHaveClass('lucide-repeat-changed')
    })

    it('marks a detached task another app gave a rule as a series', () => {
      const t = todo({
        title: 'Water the roses',
        detachedFrom: 'u-series',
        rrule: 'FREQ=DAILY',
        recurring: true,
        due: '2026-10-08T00:00:00Z',
        dueAllDay: true,
      })
      renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />)
      expect(screen.getByRole('img', { name: 'Every day' })).not.toHaveClass('lucide-repeat-changed')
      expect(screen.queryByRole('img', { name: 'Detached from its series' })).toBeNull()
    })

    describe('a change of its current repeat', () => {
      // Due Monday, Oct 5, on Mondays and Thursdays; Monday's is the current repeat.
      const series = todo({
        title: 'Water the flowers',
        etag: '"5"',
        due: '2026-10-05T00:00:00Z',
        dueAllDay: true,
        rrule: 'FREQ=WEEKLY;BYDAY=MO,TH',
        recurring: true,
        fixedDays: true,
        recurrenceId: '2026-10-05T00:00:00Z',
        next: { start: null, due: '2026-10-08T00:00:00Z' },
      })
      const question = 'This task repeats. Which repeats should change?'
      const occurrencePath = `/api/v1/todos/t1/occurrences/${encodeURIComponent('2026-10-05T00:00:00Z')}`
      /** The row of `t`, with the calendars loaded, as they are by the time the list shows a task. */
      const row = (t: Todo) =>
        renderWithProviders(<TaskRow todo={t} calendar={calendar()} colors={colors} />, (qc) => {
          qc.setQueryData(queryKeys.calendars, [calendar()])
        })
      /** The buttons of `ask`, each by its text: an option's label, then its note. */
      const buttons = (ask: HTMLElement) => within(ask).getAllByRole('button').map((b) => b.textContent)

      /** Answers a detach with the series rolled on to Thursday and the detached task as sent; returns the fetch spy. */
      function serveDetach() {
        api.setCsrfToken('tok')
        return vi.spyOn(globalThis, 'fetch').mockImplementation((_input, init) =>
          Promise.resolve(
            jsonResponse(200, {
              ...series,
              due: '2026-10-08T00:00:00Z',
              recurrenceId: '2026-10-08T00:00:00Z',
              next: { start: null, due: '2026-10-12T00:00:00Z' },
              etag: '"6"',
              detachedCopy: { ...series, ...bodyOf(init), id: 't9', uid: 'u9', rrule: '', recurring: false, detachedFrom: 'u1' },
            }),
          ),
        )
      }

      beforeEach(() => {
        // Only the date: fake timers would stall the requests.
        vi.useFakeTimers({ toFake: ['Date'] })
        vi.setSystemTime(new Date(2026, 9, 5, 12))
      })

      afterEach(() => {
        vi.useRealTimers()
      })

      it('asks which repeats a new title reaches, and gives it only to this repeat, as a task of its own', async () => {
        const fetch = serveDetach()
        const user = userEvent.setup()
        row(series)
        const field = screen.getByRole('textbox', { name: 'Title' })
        await user.clear(field)
        await user.type(field, 'Water the roses{Enter}')

        const ask = screen.getByRole('alertdialog', { name: question })
        expect(buttons(ask)).toEqual([
          'Only this repeatBecomes a task of its own. The series goes on Thu, Oct 8.',
          'All repeatsDone ones stay.',
          'Cancel',
        ])
        expect(within(ask).getByRole('button', { name: 'Only this repeat' })).toHaveFocus()
        expect(fetch).not.toHaveBeenCalled()

        await user.click(within(ask).getByRole('button', { name: 'Only this repeat' }))
        await waitFor(() => {
          expect(fetch).toHaveBeenCalledTimes(1)
        })
        const [url, init] = fetch.mock.calls[0]!
        expect(urlOf(url)).toBe(occurrencePath)
        expect(init?.method).toBe('PUT')
        expect((init?.headers as Record<string, string>)['If-Match']).toBe('"5"')
        expect(bodyOf(init)).toMatchObject({ title: 'Water the roses', due: '2026-10-05T00:00:00Z', dueAllDay: true })
        expect(bodyOf(init)).not.toHaveProperty('rrule')
        expect(screen.queryByRole('alertdialog')).toBeNull()
        // The series keeps its own title; the new one is the detached task's, in a row of its own.
        expect(field).toHaveValue('Water the flowers')
        await waitFor(() => {
          expect(field).toHaveFocus()
        })
      })

      it('renames all repeats', async () => {
        const fetch = serve(series)
        const user = userEvent.setup()
        row(series)
        const field = screen.getByRole('textbox', { name: 'Title' })
        await user.type(field, ' daily')
        await user.tab()

        await user.click(within(screen.getByRole('alertdialog', { name: question })).getByRole('button', { name: 'All repeats' }))
        await waitFor(() => {
          expect(fetch).toHaveBeenCalledTimes(1)
        })
        const [url, init] = fetch.mock.calls[0]!
        expect(urlOf(url)).toBe('/api/v1/todos/t1')
        expect(bodyOf(init)).toMatchObject({ title: 'Water the flowers daily', due: '2026-10-05T00:00:00Z' })
        expect(field).toHaveValue('Water the flowers daily')
      })

      it('restores the title on Escape, saves nothing and keeps the focus in the field', async () => {
        const fetch = serve(series)
        const user = userEvent.setup()
        row(series)
        const field = screen.getByRole('textbox', { name: 'Title' })
        await user.type(field, ' daily{Enter}')
        expect(screen.getByRole('alertdialog', { name: question })).toBeInTheDocument()

        await user.keyboard('{Escape}')
        expect(screen.queryByRole('alertdialog')).toBeNull()
        expect(field).toHaveValue('Water the flowers')
        expect(screen.getByTestId('task-row')).toBeInTheDocument()
        await waitFor(() => {
          expect(field).toHaveFocus()
        })
        await user.tab()
        expect(fetch).not.toHaveBeenCalled()
      })

      it('renames the last repeat without asking, as a single task', async () => {
        const last = { ...series, next: null }
        const fetch = serve(last)
        const user = userEvent.setup()
        row(last)
        await user.type(screen.getByRole('textbox', { name: 'Title' }), ' daily{Enter}')
        expect(screen.queryByRole('alertdialog')).toBeNull()
        await waitFor(() => {
          expect(fetch).toHaveBeenCalledTimes(1)
        })
        expect(urlOf(fetch.mock.calls[0]![0])).toBe('/api/v1/todos/t1')
      })

      it('moves only the current repeat from its picker', async () => {
        const fetch = serveDetach()
        const user = userEvent.setup()
        row(series)
        await user.click(screen.getByRole('button', { name: 'Change due date: Water the flowers' }))
        await user.click(screen.getByRole('button', { name: /^Tomorrow / }))
        const ask = screen.getByRole('alertdialog', { name: 'This task repeats. Which repeats should move?' })
        await user.click(within(ask).getByRole('button', { name: 'Only this repeat' }))

        await waitFor(() => {
          expect(fetch).toHaveBeenCalledTimes(1)
        })
        const [url, init] = fetch.mock.calls[0]!
        expect(urlOf(url)).toBe(occurrencePath)
        expect(bodyOf(init)).toMatchObject({ title: 'Water the flowers', due: '2026-10-06T00:00:00.000Z', dueAllDay: true })
      })
    })

    it('disables the checkbox for a rule Lucid cannot read', () => {
      renderWithProviders(
        <TaskRow
          todo={todo({ title: 'Water the flowers', rrule: 'FREQ=SOMETIMES', recurring: true, ruleUnsupported: true })}
          calendar={calendar()}
          colors={colors}
        />,
      )
      expect(screen.getByRole('checkbox', { name: /Water the flowers/ })).toBeDisabled()
    })
  })
})
