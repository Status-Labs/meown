package io.meown

import io.ktor.client.HttpClient
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.engine.mock.respond
import io.ktor.client.engine.mock.toByteArray
import io.ktor.client.plugins.HttpTimeout
import io.ktor.client.plugins.websocket.WebSockets
import io.ktor.client.request.HttpRequestData
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpMethod
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import io.meown.api.AgentStep
import io.meown.api.AgentSteps
import io.meown.api.Event
import io.meown.api.MeownApi
import io.meown.api.json
import io.meown.state.AppStore
import io.meown.state.MemorySessionStorage
import io.meown.state.SendStatus
import io.meown.state.UiState
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlin.test.Test
import kotlin.test.assertEquals
import kotlin.test.assertNull
import kotlin.test.assertTrue

private const val ME = """{"id":1,"username":"ada","display_name":"Ada"}"""
private const val BOB = """{"id":2,"username":"bob","display_name":""}"""

private fun msg(id: Long, author: Long, body: String, clientId: String? = null) =
    """{"id":$id,"conversation_id":10,"author_id":$author,"body":"$body","client_id":${clientId?.let { "\"$it\"" } ?: "null"},""" +
        """"created_at":"2026-12-31T12:00:0${id % 10}Z","edited_at":null,"attachments":[],"reply_to":null,"reactions":[],"preview":null,"work":null}"""

/** A fake Meown server: one DM with Bob holding one message. */
private class FakeServer {
    val requests = mutableListOf<String>()
    var nextId = 2L

    suspend fun MockRequestHandleScope.handle(req: HttpRequestData) = when {
        req.url.encodedPath == "/api/v1/auth/login" -> ok("""{"token":"t1","user":$ME}""")
        req.url.encodedPath == "/api/v1/conversations" ->
            ok("""{"conversations":[{"id":10,"kind":"dm","members":[$ME,$BOB],"last_message":${msg(1, 2, "hi ada")},"unread_count":1}]}""")
        req.url.encodedPath == "/api/v1/workspaces" -> ok("""{"workspaces":[]}""")
        req.url.encodedPath == "/api/v1/presence" -> ok("""{"online":[2]}""")
        req.url.encodedPath == "/api/v1/me" -> ok(ME)
        req.url.encodedPath == "/api/v1/conversations/10/messages" && req.method == HttpMethod.Get ->
            ok("""{"messages":[${msg(1, 2, "hi ada")}]}""")
        req.url.encodedPath == "/api/v1/conversations/10/messages" -> {
            val body = json.parseToJsonElement(req.body.toByteArray().decodeToString()) as JsonObject
            ok(msg(nextId++, 1, body["body"]!!.jsonPrimitive.content, body["client_id"]!!.jsonPrimitive.content))
        }
        req.url.encodedPath == "/api/v1/conversations/10/read" -> respond("", HttpStatusCode.NoContent)
        req.url.encodedPath == "/api/v1/agent-tasks/4/steps" -> ok(
            """{"task_id":4,"steps":[{"seq":1,"kind":"thought","output":"old"},{"seq":2,"kind":"text","output":"from the server"}]}""",
        )
        req.url.encodedPath == "/api/v1/agent-tasks/4/stop" -> respond("", HttpStatusCode.NoContent)
        else -> respond("""{"error":{"code":"not_found","message":"no such thing"}}""", HttpStatusCode.NotFound, jsonHeaders)
    }.also { requests += "${req.method.value} ${req.url.encodedPath}" }

    private val jsonHeaders = headersOf(HttpHeaders.ContentType, "application/json")
    private fun MockRequestHandleScope.ok(body: String) = respond(body, HttpStatusCode.OK, jsonHeaders)

    fun client() = HttpClient(MockEngine { handle(it) }) {
        expectSuccess = false
        install(WebSockets)
        install(HttpTimeout)
    }
}

class StoreTest {
    private suspend fun AppStore.await(what: String, cond: (UiState) -> Boolean): UiState =
        withContext(Dispatchers.Default) {
            try {
                withTimeout(5_000) { state.first(cond) }
            } catch (e: Exception) {
                throw AssertionError("timed out waiting for $what; state: ${state.value}", e)
            }
        }

    @Test
    fun signInLoadSendAndEvents() = runTest {
        val server = FakeServer()
        val http = server.client()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val storage = MemorySessionStorage()
        val store = AppStore(storage, { s, t -> MeownApi(s, t, http) }, scope)
        try {
            assertNull(store.signIn("chat.example.com", "ada", "pw", signup = false))
            assertEquals("https://chat.example.com", storage.server)
            assertEquals("t1", storage.session?.token)

            var s = store.await("conversations") { it.conversations.isNotEmpty() }
            assertEquals("bob", s.conversations[0].title(1), "a DM is named after the other person")
            assertEquals(1, s.unread[10])

            store.setActive(10)
            s = store.await("messages") { it.threads[10]?.loaded == true }
            assertEquals(listOf("hi ada"), s.threads[10]!!.messages.map { it.message.body })
            assertNull(s.unread[10], "opening a conversation reads it")

            store.send(10, "  hello bob  ")
            s = store.await("sent") { st -> st.threads[10]!!.messages.lastOrNull()?.status == SendStatus.Sent && st.threads[10]!!.messages.size == 2 }
            val sent = s.threads[10]!!.messages.last()
            assertEquals("hello bob", sent.message.body)
            assertEquals(2, sent.message.id)
            assertEquals(sent.message.client_id, sent.key, "the key stays the client_id")

            // The server also echoes our message over the socket: no duplicate.
            store.onEvent(Event.MessageCreated(json.decodeFromString(msg(2, 1, "hello bob", sent.key))))
            assertEquals(2, store.state.value.threads[10]!!.messages.size)

            // Bob answers while we're looking: shown, and not counted as unread.
            store.onEvent(Event.MessageCreated(json.decodeFromString(msg(3, 2, "hey"))))
            s = store.state.value
            assertEquals(listOf("hi ada", "hello bob", "hey"), s.threads[10]!!.messages.map { it.message.body })
            assertEquals("hey", s.conversations[0].last_message?.body)
            assertNull(s.unread[10])

            store.onEvent(Event.MessageDeleted(10, 1))
            assertEquals(listOf(2L, 3L), store.state.value.threads[10]!!.messages.map { it.message.id })

            // Away from the conversation, new messages count as unread.
            store.setActive(null)
            store.onEvent(Event.MessageCreated(json.decodeFromString(msg(4, 2, "you there?"))))
            assertEquals(1, store.state.value.unread[10])

            store.onEvent(Event.Typing(10, 2))
            assertTrue(2L in store.state.value.typing[10].orEmpty())
            store.onEvent(Event.MessageCreated(json.decodeFromString(msg(5, 2, "ok"))))
            assertTrue(2L !in store.state.value.typing[10].orEmpty(), "sending a message ends typing")
        } finally {
            scope.cancel()
        }
    }

    @Test
    fun failedSendCanBeRetried() = runTest {
        var down = true
        val server = FakeServer()
        val http = HttpClient(MockEngine { req ->
            if (down && req.method == HttpMethod.Post && req.url.encodedPath.endsWith("/messages")) {
                throw IllegalStateException("offline")
            }
            with(server) { handle(req) }
        }) { expectSuccess = false; install(WebSockets); install(HttpTimeout) }
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val store = AppStore(MemorySessionStorage(), { s, t -> MeownApi(s, t, http) }, scope)
        try {
            store.signIn("https://chat.example.com", "ada", "pw", signup = false)
            store.setActive(10)
            store.await("messages") { it.threads[10]?.loaded == true }

            store.send(10, "are you there")
            var s = store.await("failed") { it.threads[10]!!.messages.last().status == SendStatus.Failed }
            val key = s.threads[10]!!.messages.last().key

            down = false
            store.retry(10, key)
            s = store.await("retried") { it.threads[10]!!.messages.last().status == SendStatus.Sent }
            assertEquals(key, s.threads[10]!!.messages.last().key)
            assertEquals(2, s.threads[10]!!.messages.size)
        } finally {
            scope.cancel()
        }
    }

    @Test
    fun badLoginShowsTheServersMessage() = runTest {
        val http = HttpClient(MockEngine {
            respond(
                """{"error":{"code":"invalid_credentials","message":"wrong username or password"}}""",
                HttpStatusCode.Unauthorized,
                headersOf(HttpHeaders.ContentType, "application/json"),
            )
        }) { expectSuccess = false; install(HttpTimeout) }
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val store = AppStore(MemorySessionStorage(), { s, t -> MeownApi(s, t, http) }, scope)
        try {
            assertEquals("Wrong username or password.", store.signIn("x.example", "ada", "nope", signup = false))
            assertNull(store.state.value.session)
        } finally {
            scope.cancel()
        }
    }

    @Test
    fun followsAndStopsAnAgent() = runTest {
        val server = FakeServer()
        val http = server.client()
        val scope = CoroutineScope(SupervisorJob() + Dispatchers.Default)
        val store = AppStore(MemorySessionStorage(), { s, t -> MeownApi(s, t, http) }, scope)
        try {
            assertNull(store.signIn("chat.example.com", "ada", "pw", signup = false))
            fun step(seq: Int, out: String) = Event.AgentStepsChanged(AgentSteps(4, listOf(AgentStep(seq, "thought", output = out))))

            // Steps of tasks nobody opened aren't kept.
            store.onEvent(step(1, "ignored"))
            assertNull(store.state.value.steps[4])

            // An event that beats the first load wins over the server's older copy.
            store.loadSteps(4)
            store.onEvent(step(1, "new"))
            var s = store.await("steps") { 2 in it.steps[4].orEmpty() }
            assertEquals(mapOf(1 to "new", 2 to "from the server"), s.steps[4]!!.mapValues { it.value.output })

            // Later ones arrive as events.
            store.onEvent(step(3, "more"))
            assertEquals(listOf(1, 2, 3), store.state.value.steps[4]!!.keys.sorted())

            store.stopAgent(4)
            withContext(Dispatchers.Default) { withTimeout(5_000) { while ("POST /api/v1/agent-tasks/4/stop" !in server.requests) kotlinx.coroutines.delay(10) } }
        } finally {
            scope.cancel()
        }
    }

    @Test
    fun normalizesServerAddresses() {
        assertEquals("https://chat.example.com", AppStore.normalizeServer(" chat.example.com/ "))
        assertEquals("http://10.0.2.2:8080", AppStore.normalizeServer("http://10.0.2.2:8080"))
        assertNull(AppStore.normalizeServer("  "))
    }
}
