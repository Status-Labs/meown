package io.meown.api

import kotlinx.serialization.Serializable

// The JSON the server sends (server/internal/store), the same shapes as web/src/api.rs.
// Fields the app doesn't use yet are left out; the JSON parser ignores unknown keys.

@Serializable
data class User(
    val id: Long,
    val username: String,
    val display_name: String = "",
    /** Avatar blob key; see [MeownApi.avatarUrl]. */
    val avatar: String? = null,
    val bot: Boolean = false,
) {
    val name: String get() = display_name.ifBlank { username }
}

@Serializable
data class Session(val token: String, val user: User)

@Serializable
data class Attachment(
    val id: Long,
    val name: String,
    val content_type: String,
    val size: Long,
    val width: Int? = null,
    val height: Int? = null,
    /** Signed, server-relative link to the file. */
    val url: String,
    /** Smaller preview for large images. */
    val thumb_url: String? = null,
) {
    val isImage: Boolean get() = width != null && height != null
}

@Serializable
data class ReplyRef(val id: Long, val author_id: Long, val body: String, val deleted: Boolean = false)

@Serializable
data class Reaction(val emoji: String, val user_ids: List<Long>)

@Serializable
data class Preview(
    val url: String,
    val site: String = "",
    val title: String = "",
    val description: String = "",
    val image_only: Boolean = false,
    val width: Int? = null,
    val height: Int? = null,
    val image_url: String? = null,
)

/** The AI agent's task whose progress a message shows. */
@Serializable
data class Work(val task_id: Long, val state: String, val stopping: Boolean = false) {
    val active: Boolean get() = state == "queued" || state == "running"
}

/** One thing an AI agent did in a task. */
@Serializable
data class AgentStep(
    val seq: Int,
    /** thought, text (what it said) or tool */
    val kind: String,
    /** What a tool is doing, or empty. */
    val title: String = "",
    val input: String = "",
    /** What the tool answered, or the text of a thought or text. */
    val output: String = "",
    /** For tools: pending, in_progress, completed or failed. */
    val status: String = "",
)

@Serializable
data class AgentSteps(val task_id: Long, val steps: List<AgentStep> = emptyList())

@Serializable
data class Message(
    val id: Long,
    val conversation_id: Long,
    val author_id: Long,
    val body: String,
    val client_id: String? = null,
    val created_at: String,
    val edited_at: String? = null,
    val attachments: List<Attachment> = emptyList(),
    val reply_to: ReplyRef? = null,
    val reactions: List<Reaction> = emptyList(),
    val preview: Preview? = null,
    val work: Work? = null,
) {
    /** One line for the conversation list and notifications. */
    val summary: String
        get() = when {
            body.isNotEmpty() -> body
            attachments.isEmpty() -> ""
            attachments.size == 1 && attachments[0].isImage -> "📷 Photo"
            attachments.size == 1 -> "📎 ${attachments[0].name}"
            else -> "📎 ${attachments.size} files"
        }
}

@Serializable
data class Conversation(
    val id: Long,
    /** "dm", "channel" or "task" */
    val kind: String,
    val workspace_id: Long? = null,
    val name: String? = null,
    val private: Boolean = false,
    val has_guests: Boolean = false,
    val members: List<User> = emptyList(),
    /** People who left and bots that were removed. */
    val former_members: List<User> = emptyList(),
    val last_message: Message? = null,
    /** Only in the conversation list: the server's unread count for you. */
    val unread_count: Int? = null,
    val last_read_id: Long? = null,
) {
    val isChannel: Boolean get() = kind == "channel"
    val isDm: Boolean get() = kind == "dm"

    /** "#general" for a channel; the other people's names for a DM. */
    fun title(me: Long): String = when {
        isChannel -> "#${name.orEmpty()}"
        kind == "task" -> name.orEmpty()
        else -> members.filter { it.id != me }.joinToString(", ") { it.name }.ifEmpty { "Just you" }
    }

    /** The other person in a one-to-one DM. */
    fun peer(me: Long): User? = if (isDm) members.singleOrNull { it.id != me } else null

    fun user(id: Long): User? = members.firstOrNull { it.id == id } ?: former_members.firstOrNull { it.id == id }
}

@Serializable
data class Workspace(
    val id: Long,
    val name: String,
    /** The current user's role: "owner", "member", "guest" or "bot". */
    val role: String,
)

// ---- projects and tasks ----

@Serializable
data class Project(
    val id: Long,
    val workspace_id: Long,
    /** Starts its tasks' refs, like WEM-12. */
    val key: String,
    val name: String,
    val archived: Boolean = false,
    /** The bots and AI agents that can use it. */
    val bots: List<User> = emptyList(),
)

@Serializable
data class TaskSource(val conversation_id: Long, val message_id: Long)

@Serializable
data class Task(
    val id: Long,
    val project_id: Long,
    val number: Long,
    /** Like WEM-12. */
    val ref: String,
    /** The task's discussion. Its members follow the task. */
    val conversation_id: Long,
    val title: String,
    val body: String = "",
    /** todo, doing, blocked, done or dropped */
    val status: String,
    /** high, normal or low */
    val priority: String = "normal",
    val assignee: User? = null,
    val created_by: User,
    val source: TaskSource? = null,
    val created_at: String,
    val updated_at: String,
    val closed_at: String? = null,
)

/** One change to a task: each changed field with its old and new value. */
@Serializable
data class TaskEvent(val actor: User, val change: Map<String, List<String?>> = emptyMap(), val created_at: String)

@Serializable
data class TaskDetail(val task: Task, val history: List<TaskEvent> = emptyList(), val conversation: Conversation)

/** Someone in a workspace, with their role there. */
@Serializable
data class Member(
    val id: Long,
    val username: String,
    val display_name: String = "",
    val avatar: String? = null,
    val role: String,
) {
    fun toUser() = User(id, username, display_name, avatar)
}

@Serializable
internal data class Projects(val projects: List<Project>)

@Serializable
internal data class Tasks(val tasks: List<Task>)

@Serializable
internal data class Members(val members: List<Member>)

@Serializable
internal data class Conversations(val conversations: List<Conversation>)

@Serializable
internal data class Messages(val messages: List<Message>)

@Serializable
internal data class Workspaces(val workspaces: List<Workspace>)

@Serializable
internal data class Users(val users: List<User>)

@Serializable
internal data class Presence(val online: List<Long>)

@Serializable
internal data class ErrorBody(val error: ErrorDetail)

@Serializable
internal data class ErrorDetail(val code: String, val message: String)
