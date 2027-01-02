package io.meown.api

import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.decodeFromJsonElement
import kotlinx.serialization.json.jsonPrimitive

/** A live event from GET /api/v1/events: `{"type": ..., "data": ...}`. Types the app doesn't use are dropped. */
sealed interface Event {
    /** A new message, in a conversation or (`task.message`) a task's discussion. */
    data class MessageCreated(val message: Message) : Event
    data class MessageUpdated(val message: Message) : Event
    data class MessageDeleted(val conversationId: Long, val id: Long) : Event
    data class ConversationChanged(val conversation: Conversation) : Event
    data class WorkspaceJoined(val workspace: Workspace) : Event
    data class WorkspaceLeft(val workspaceId: Long) : Event
    data class UserUpdated(val user: User) : Event
    data class TaskUpdated(val task: Task) : Event
    data class ProjectUpdated(val project: Project) : Event
    /** New or changed steps of an AI agent's task. */
    data class AgentStepsChanged(val steps: AgentSteps) : Event
    data class Typing(val conversationId: Long, val userId: Long) : Event
    data class PresenceChanged(val userId: Long, val online: Boolean) : Event

    /** Read on one of your devices. */
    data class Read(val conversationId: Long, val lastReadId: Long) : Event

    companion object {
        fun parse(text: String): Event? = runCatching {
            val env = json.parseToJsonElement(text) as JsonObject
            val type = env["type"]?.jsonPrimitive?.content ?: return null
            val data = env["data"] ?: return null
            fun ids() = json.decodeFromJsonElement<Ids>(data)
            when (type) {
                "message.created", "task.message" -> MessageCreated(data.decode())
                "task.updated" -> TaskUpdated(data.decode())
                "project.updated" -> ProjectUpdated(data.decode())
                "agent.steps" -> AgentStepsChanged(data.decode())
                "message.updated" -> MessageUpdated(data.decode())
                "message.deleted" -> ids().let { MessageDeleted(it.conversation_id, it.id) }
                "conversation.created", "conversation.updated" -> ConversationChanged(data.decode())
                "workspace.joined" -> WorkspaceJoined(data.decode())
                "workspace.left" -> WorkspaceLeft(ids().workspace_id)
                "user.updated" -> UserUpdated(data.decode())
                "typing" -> ids().let { Typing(it.conversation_id, it.user_id) }
                "presence" -> ids().let { PresenceChanged(it.user_id, it.online) }
                "conversation.read" -> ids().let { Read(it.conversation_id, it.last_read_id) }
                else -> null
            }
        }.getOrNull()

        private inline fun <reified T> JsonElement.decode(): T = json.decodeFromJsonElement(this)
    }
}

/** The small events, which carry only ids. */
@Serializable
private data class Ids(
    val id: Long = 0,
    val conversation_id: Long = 0,
    val workspace_id: Long = 0,
    val last_read_id: Long = 0,
    val user_id: Long = 0,
    val online: Boolean = false,
)
