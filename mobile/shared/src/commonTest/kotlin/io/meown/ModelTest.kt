package io.meown

import io.meown.api.Event
import io.meown.api.Conversation
import io.meown.api.Message
import io.meown.api.Project
import io.meown.api.Workspace
import io.meown.state.UiState
import io.meown.state.ChatMessage
import io.meown.state.SendStatus
import io.meown.state.mergeAll
import io.meown.ui.dayLabel
import io.meown.ui.humanSize
import io.meown.ui.shortWhen
import kotlinx.datetime.LocalDate
import kotlinx.datetime.TimeZone
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertIs
import kotlin.test.assertNull

class ModelTest {
    private fun m(id: Long, clientId: String? = null, body: String = "m$id") =
        Message(id = id, conversation_id = 1, author_id = 1, body = body, client_id = clientId, created_at = "2026-12-31T12:00:00Z")

    private fun sent(id: Long, clientId: String? = null) = ChatMessage(clientId ?: "m$id", m(id, clientId))

    @Test
    fun mergeKeepsOrderAndReplacesPendingCopies() {
        val pending = ChatMessage("c1", m(0, "c1", "hello"), SendStatus.Sending)
        val existing = listOf(sent(1), sent(3), pending)

        // The server's copy of our pending message replaces it, under the same key.
        val merged = listOf(ChatMessage("c1", m(4, "c1", "hello"))).mergeAll(existing)
        assertEquals(listOf(1L, 3L, 4L), merged.map { it.message.id })
        assertEquals("c1", merged.last().key)
        assertEquals(SendStatus.Sent, merged.last().status)

        // Older messages go in id order; pending ones stay last.
        val older = listOf(sent(2)).mergeAll(existing)
        assertEquals(listOf(1L, 2L, 3L, 0L), older.map { it.message.id })

        // An edit replaces the message with that id.
        val edited = listOf(ChatMessage("m3", m(3, body = "edited"))).mergeAll(existing)
        assertEquals("edited", edited.first { it.message.id == 3L }.message.body)
        assertEquals(3, edited.size)
    }

    @Test
    fun mergeMatchesById() {
        // Sent from another device with a client_id we never saw: still one copy, keyed as we first saw it.
        val existing = listOf(sent(5))
        val merged = listOf(ChatMessage("other-device", m(5, "other-device"))).mergeAll(existing)
        assertEquals(listOf("m5"), merged.map { it.key })
    }

    @Test
    fun parsesEvents() {
        val created = Event.parse(
            """{"type":"message.created","data":{"id":7,"conversation_id":3,"author_id":2,"body":"hi","client_id":null,"created_at":"2026-12-31T10:00:00Z","attachments":[],"reactions":[],"new_field":1}}""",
        )
        assertIs<Event.MessageCreated>(created)
        assertEquals("hi", created.message.body)

        assertEquals(Event.MessageDeleted(3, 7), Event.parse("""{"type":"message.deleted","data":{"id":7,"conversation_id":3}}"""))
        assertEquals(Event.Typing(3, 2), Event.parse("""{"type":"typing","data":{"conversation_id":3,"user_id":2}}"""))
        assertEquals(Event.PresenceChanged(2, true), Event.parse("""{"type":"presence","data":{"user_id":2,"online":true}}"""))
        assertEquals(Event.Read(3, 9), Event.parse("""{"type":"conversation.read","data":{"conversation_id":3,"last_read_id":9}}"""))
        val steps = Event.parse("""{"type":"agent.steps","data":{"task_id":4,"steps":[{"seq":1,"kind":"tool","title":"Read file","input":"a.go","output":"","status":"in_progress"}]}}""")
        assertIs<Event.AgentStepsChanged>(steps)
        assertEquals(4, steps.steps.task_id)
        assertEquals("Read file", steps.steps.steps.single().title)
        assertNull(Event.parse("not json"))
    }

    @Test
    fun findsTasksAndTheirUnread() {
        val task = """{"id":5,"project_id":2,"number":12,"ref":"WEM-12","conversation_id":40,"title":"Ship it","status":"doing",
            "priority":"high","assignee":null,"created_by":{"id":1,"username":"ada"},"source":null,
            "created_at":"2026-12-31T10:00:00Z","updated_at":"2026-12-31T11:00:00Z","closed_at":null}""".trimIndent()
        val updated = Event.parse("""{"type":"task.updated","data":$task}""")
        assertIs<Event.TaskUpdated>(updated)
        assertEquals("WEM-12", updated.task.ref)
        val msg = Event.parse("""{"type":"task.message","data":{"id":9,"conversation_id":40,"author_id":2,"body":"done?","created_at":"2026-12-31T12:00:00Z"}}""")
        assertIs<Event.MessageCreated>(msg)

        val wem = Project(id = 2, workspace_id = 7, key = "WEM", name = "WeMail")
        val discussion = Conversation(id = 40, kind = "task", workspace_id = 7, name = "WEM-12")
        val s = UiState(
            workspaces = listOf(Workspace(7, "Status Labs", "member"), Workspace(8, "Home", "owner")),
            workspaceId = 99, // gone: falls back to the first
            projects = listOf(wem, Project(id = 3, workspace_id = 7, key = "OLD", name = "Old", archived = true)),
            conversations = listOf(discussion, Conversation(id = 41, kind = "channel", workspace_id = 7, name = "general")),
            unread = mapOf(40L to 2, 41L to 1),
            tasks = mapOf(2L to listOf(updated.task)),
        )
        assertEquals(7, s.currentWorkspace?.id)
        assertEquals(listOf(wem), s.projects(7), "archived projects are hidden")
        assertEquals(wem, s.projectOf(discussion))
        assertEquals(updated.task, s.taskOf(40))
        assertEquals(2, s.unread(wem))
        assertEquals(3, s.unread(s.workspaces[0]), "channels and projects")
        assertEquals(0, s.unread(s.workspaces[1]))
    }

    @Test
    fun formatsTimes() {
        val now = LocalDate(2026, 12, 31) // a Thursday
        assertEquals("12:05", shortWhen("2026-12-31T12:05:00Z", TimeZone.UTC, now))
        assertEquals("Mon", shortWhen("2026-12-28T09:00:00Z", TimeZone.UTC, now))
        assertEquals("Dec 3", shortWhen("2026-12-03T09:00:00Z", TimeZone.UTC, now))
        assertEquals("Today", dayLabel(now, now))
        assertEquals("Yesterday", dayLabel(LocalDate(2026, 12, 30), now))
        assertEquals("Monday, Dec 28", dayLabel(LocalDate(2026, 12, 28), now))
        assertEquals("Mar 3, 2025", dayLabel(LocalDate(2025, 3, 3), now))
        assertEquals("1.2 MB", humanSize(1_234_567))
        assertEquals("12 KB", humanSize(12_000))
    }
}
