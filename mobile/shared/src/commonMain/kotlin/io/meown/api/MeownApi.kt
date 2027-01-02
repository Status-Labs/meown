package io.meown.api

import io.ktor.client.HttpClient
import io.ktor.client.engine.HttpClientEngineFactory
import io.ktor.client.plugins.HttpTimeout
import io.ktor.client.plugins.timeout
import io.ktor.client.plugins.websocket.WebSockets
import io.ktor.client.plugins.websocket.webSocket
import io.ktor.client.request.HttpRequestBuilder
import io.ktor.client.request.header
import io.ktor.client.request.request
import io.ktor.client.request.setBody
import io.ktor.client.statement.bodyAsText
import io.ktor.http.ContentType
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.contentType
import io.ktor.http.encodeURLParameter
import io.ktor.http.encodeURLPathPart
import io.ktor.http.isSuccess
import io.ktor.websocket.Frame
import io.ktor.websocket.readText
import kotlinx.coroutines.CancellationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray

/** The platform's HTTP engine: OkHttp on Android, URLSession on iOS. */
expect fun httpEngine(): HttpClientEngineFactory<*>

/** Why a request failed, with a message to show. */
sealed class ApiException(message: String, cause: Throwable? = null) : Exception(message, cause) {
    /** The token is no longer valid; the user must sign in again. */
    class Unauthorized : ApiException("Please sign in again.")

    /** The server rejected the request. */
    class Server(val code: String, message: String) : ApiException(sentence(message))

    /** Network failure or a response we couldn't read; worth retrying. */
    class Network(cause: Throwable? = null) : ApiException("Can't reach the server.", cause)
}

/** "username taken" -> "Username taken." like the web client shows it. */
private fun sentence(s: String): String =
    s.replaceFirstChar { it.uppercase() }.trimEnd('.') + "."

val json = Json {
    ignoreUnknownKeys = true
    explicitNulls = false
    coerceInputValues = true
}

/** Client for the Meown HTTP API at `server`/api/v1, e.g. "https://chat.example.com". */
class MeownApi(
    val server: String,
    private val token: String? = null,
    private val http: HttpClient = defaultClient(),
) {
    private val base = "${server.trimEnd('/')}/api/v1"

    fun withToken(token: String) = MeownApi(server, token, http)

    /** A server-relative path (e.g. a signed file link) as a full URL. */
    fun abs(path: String): String = if (path.startsWith("http")) path else server.trimEnd('/') + path

    fun avatarUrl(key: String) = "$base/avatars/${key.encodeURLPathPart()}"

    private suspend fun call(
        method: HttpMethod,
        path: String,
        body: JsonElement? = null,
    ): String {
        val resp = try {
            http.request("$base$path") {
                this.method = method
                auth()
                timeout {
                    connectTimeoutMillis = 15_000
                    requestTimeoutMillis = 30_000
                }
                if (body != null) {
                    contentType(ContentType.Application.Json)
                    setBody(body.toString())
                }
            }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            throw ApiException.Network(e)
        }
        val text = try {
            resp.bodyAsText()
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            throw ApiException.Network()
        }
        if (resp.status.isSuccess()) return text
        val err = runCatching { json.decodeFromString<ErrorBody>(text).error }.getOrNull()
        throw when {
            // Only a rejected token ends the session; a 401 from login ("invalid_credentials") is a normal error.
            err?.code == "unauthorized" -> ApiException.Unauthorized()
            err != null -> ApiException.Server(err.code, err.message)
            resp.status == HttpStatusCode.Unauthorized -> ApiException.Unauthorized()
            else -> ApiException.Network()
        }
    }

    private fun HttpRequestBuilder.auth() {
        token?.let { header("Authorization", "Bearer $it") }
    }

    private suspend inline fun <reified T> get(path: String): T = decode(call(HttpMethod.Get, path))

    private suspend inline fun <reified T> send(method: HttpMethod, path: String, body: JsonElement? = null): T =
        decode(call(method, path, body))

    private inline fun <reified T> decode(text: String): T = try {
        json.decodeFromString<T>(text)
    } catch (_: Exception) {
        throw ApiException.Network()
    }

    // ---- auth ----

    suspend fun login(username: String, password: String): Session =
        send(HttpMethod.Post, "/auth/login", buildJsonObject {
            put("username", username)
            put("password", password)
        })

    /** `invite` is the code from an /invite/ link, needed when the server is invite-only. */
    suspend fun signup(username: String, password: String, invite: String? = null): Session =
        send(HttpMethod.Post, "/auth/signup", buildJsonObject {
            put("username", username)
            put("password", password)
            invite?.let { put("invite", it) }
        })

    suspend fun logout() {
        try {
            call(HttpMethod.Post, "/auth/logout")
        } catch (_: ApiException) {
            // Signed out here either way.
        }
    }

    suspend fun me(): User = get("/me")

    // ---- conversations ----

    /** Includes the discussions of tasks you follow (kind "task"). */
    suspend fun conversations(): List<Conversation> = get<Conversations>("/conversations?tasks=1").conversations

    suspend fun workspaces(): List<Workspace> = get<Workspaces>("/workspaces").workspaces

    suspend fun openDm(username: String): Conversation =
        send(HttpMethod.Post, "/dms", buildJsonObject { put("username", username) })

    suspend fun searchUsers(q: String): List<User> = get<Users>("/users?q=${q.encodeURLParameter()}").users

    suspend fun presence(): List<Long> = get<Presence>("/presence").online

    // ---- messages ----

    /** Newest messages before `before`, or (with `after`) the ones after it. Always ascending. */
    suspend fun messages(conv: Long, before: Long? = null, after: Long? = null, limit: Int = 50): List<Message> {
        var path = "/conversations/$conv/messages?limit=$limit"
        before?.let { path += "&before=$it" }
        after?.let { path += "&after=$it" }
        return get<Messages>(path).messages
    }

    /** Retries with the same `clientId` are safe: the server answers with the message it already has. */
    suspend fun sendMessage(conv: Long, body: String, clientId: String, replyTo: Long? = null): Message =
        send(HttpMethod.Post, "/conversations/$conv/messages", buildJsonObject {
            put("body", body)
            put("client_id", clientId)
            putJsonArray("attachment_ids") {}
            replyTo?.let { put("reply_to_id", it) }
        })

    suspend fun editMessage(id: Long, body: String): Message =
        send(HttpMethod.Patch, "/messages/$id", buildJsonObject { put("body", body) })

    suspend fun deleteMessage(id: Long) {
        call(HttpMethod.Delete, "/messages/$id")
    }

    suspend fun react(id: Long, emoji: String, on: Boolean): Message =
        send(if (on) HttpMethod.Put else HttpMethod.Delete, "/messages/$id/reactions/${emoji.encodeURLPathPart()}")

    suspend fun markRead(conv: Long, messageId: Long) {
        call(HttpMethod.Post, "/conversations/$conv/read", buildJsonObject { put("message_id", messageId) })
    }

    suspend fun typing(conv: Long) {
        call(HttpMethod.Post, "/conversations/$conv/typing")
    }

    suspend fun search(q: String): List<Message> = get<Messages>("/search?q=${q.encodeURLParameter()}").messages

    suspend fun members(workspace: Long): List<Member> = get<Members>("/workspaces/$workspace/members").members

    // ---- projects and tasks ----

    /** The projects you can use, in all your workspaces. */
    suspend fun projects(): List<Project> = get<Projects>("/projects").projects

    /** Open tasks by priority, then the latest closed ones. */
    suspend fun tasks(project: Long): List<Task> = get<Tasks>("/projects/$project/tasks").tasks

    suspend fun task(project: Long, number: Long): TaskDetail = get("/projects/$project/tasks/$number")

    /** `assignee` is a username, empty for nobody. Giving a task to an AI agent starts the agent. */
    suspend fun createTask(project: Long, title: String, body: String, priority: String, assignee: String): Task =
        send(HttpMethod.Post, "/projects/$project/tasks", buildJsonObject {
            put("title", title)
            put("body", body)
            put("priority", priority)
            put("assignee", assignee)
        })

    /** Changes the given fields: title, body, status, priority or assignee (a username, empty for nobody). */
    suspend fun updateTask(project: Long, number: Long, fields: Map<String, String>): Task =
        send(HttpMethod.Patch, "/projects/$project/tasks/$number", buildJsonObject {
            for ((k, v) in fields) put(k, v)
        })

    // ---- AI agents ----

    /** What an agent did in a task; the id is in its progress message's work. */
    suspend fun agentSteps(task: Long): AgentSteps = get("/agent-tasks/$task/steps")

    suspend fun stopAgent(task: Long) {
        call(HttpMethod.Post, "/agent-tasks/$task/stop")
    }

    // ---- live events ----

    /**
     * Connects to the event stream and calls [onEvent] for each event until the socket closes.
     * [onOpen] runs once the connection is up. Throws when it can't connect.
     */
    suspend fun events(onOpen: suspend () -> Unit, onEvent: suspend (Event) -> Unit) {
        val ws = server.trimEnd('/').replaceFirst("https://", "wss://").replaceFirst("http://", "ws://")
        http.webSocket("$ws/api/v1/events?token=${token.orEmpty().encodeURLParameter()}") {
            onOpen()
            for (frame in incoming) {
                if (frame is Frame.Text) Event.parse(frame.readText())?.let { onEvent(it) }
            }
        }
    }

    companion object {
        fun defaultClient() = HttpClient(httpEngine()) {
            expectSuccess = false
            // Notices a dead connection (e.g. after the phone changed networks) within a minute.
            install(WebSockets) { pingIntervalMillis = 20_000 }
            install(HttpTimeout)
        }
    }
}
