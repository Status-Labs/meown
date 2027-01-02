package io.meown.state

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import io.meown.api.AgentStep
import io.meown.api.AgentSteps
import io.meown.api.ApiException
import io.meown.api.Conversation
import io.meown.api.Event
import io.meown.api.MeownApi
import io.meown.api.Message
import io.meown.api.Project
import io.meown.api.Task
import io.meown.api.TaskEvent
import io.meown.api.Reaction
import io.meown.api.Session
import io.meown.api.User
import io.meown.api.Workspace
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlin.time.Clock
import kotlin.uuid.Uuid

enum class SendStatus { Sent, Sending, Failed }

/** A message as the app shows it: from the server, or one of ours still on its way. */
data class ChatMessage(
    /** Stable across the send: our client_id for messages sent here, else "m<id>". */
    val key: String,
    /** For a pending message, id is 0 and created_at is when it was written. */
    val message: Message,
    val status: SendStatus = SendStatus.Sent,
)

/** A task that was opened: its discussion to show, and what happened to it. */
data class TaskOpened(val conversationId: Long, val history: List<TaskEvent>)

/** The loaded part of one conversation, oldest first. */
data class Thread(
    val messages: List<ChatMessage> = emptyList(),
    val loaded: Boolean = false,
    val hasOlder: Boolean = true,
    val loadingOlder: Boolean = false,
    val error: String? = null,
)

data class UiState(
    val session: Session? = null,
    val server: String = "",
    val conversations: List<Conversation> = emptyList(),
    val workspaces: List<Workspace> = emptyList(),
    val loadingConversations: Boolean = false,
    val error: String? = null,
    /** Unread messages per conversation. */
    val unread: Map<Long, Int> = emptyMap(),
    val threads: Map<Long, Thread> = emptyMap(),
    val online: Set<Long> = emptySet(),
    /** Who is typing where: conversation -> user -> when it stops showing (epoch ms). */
    val typing: Map<Long, Map<Long, Long>> = emptyMap(),
    /** The live event stream is up. */
    val connected: Boolean = false,
    /** The workspace the home screen shows, as chosen (see [currentWorkspace]). */
    val workspaceId: Long? = null,
    /** Projects in all your workspaces, by name. */
    val projects: List<Project> = emptyList(),
    /** The tasks of boards that were opened: open ones by priority, then closed ones, newest first. */
    val tasks: Map<Long, List<Task>> = emptyMap(),
    /** Who can be given tasks in a workspace: its owners and members (bots come from the project). */
    val people: Map<Long, List<User>> = emptyMap(),
    /** What AI agents did, by task and step, for the tasks whose steps were opened. */
    val steps: Map<Long, Map<Int, AgentStep>> = emptyMap(),
) {
    val me: Long get() = session?.user?.id ?: 0

    /** Guests can't watch or stop agents. */
    fun isGuest(c: Conversation?): Boolean = c?.workspace_id?.let { w -> workspaces.any { it.id == w && it.role == "guest" } } ?: false

    fun conversation(id: Long) = conversations.firstOrNull { it.id == id }

    /** The chosen workspace, or the first one if that's gone. */
    val currentWorkspace: Workspace?
        get() = workspaces.firstOrNull { it.id == workspaceId } ?: workspaces.firstOrNull()

    /** A workspace's channels, by name, like the web sidebar. */
    fun channels(ws: Long) = conversations.filter { it.workspace_id == ws && it.isChannel }.sortedBy { it.name.orEmpty().lowercase() }

    fun projects(ws: Long) = projects.filter { it.workspace_id == ws && !it.archived }

    fun project(id: Long) = projects.firstOrNull { it.id == id }

    /** The project of a task's discussion, from its name (the task's ref, like WEM-12). */
    fun projectOf(c: Conversation): Project? {
        val key = c.name?.substringBefore('-') ?: return null
        return projects.firstOrNull { it.key == key && it.workspace_id == c.workspace_id } ?: projects.firstOrNull { it.key == key }
    }

    /** The task whose discussion `conv` is, if its board is loaded. */
    fun taskOf(conv: Long): Task? = tasks.values.firstNotNullOfOrNull { list -> list.firstOrNull { it.conversation_id == conv } }

    /** Unread messages in a project's task discussions. */
    fun unread(p: Project): Int = conversations
        .filter { it.kind == "task" && it.workspace_id == p.workspace_id && it.name.orEmpty().startsWith("${p.key}-") }
        .sumOf { unread[it.id] ?: 0 }

    /** Unread messages in a workspace's channels and projects. */
    fun unread(ws: Workspace): Int =
        channels(ws.id).sumOf { unread[it.id] ?: 0 } + projects(ws.id).sumOf { unread(it) }

    /** Who a project's tasks can be given to. */
    fun assignees(p: Project): List<User> = people[p.workspace_id].orEmpty() + p.bots
}

/**
 * Everything the app knows, and the actions that change it. The same model as the web client
 * (web/src/state.rs): messages are sent optimistically with a client_id and matched up when the
 * server echoes them, live events keep it current, and after a reconnect the open
 * conversations are re-synced.
 */
class AppStore(
    private val storage: SessionStorage = SettingsSessionStorage(),
    private val apiFor: (server: String, token: String?) -> MeownApi = { s, t -> MeownApi(s).let { if (t != null) it.withToken(t) else it } },
    scope: CoroutineScope? = null,
) : ViewModel() {
    private val scope: CoroutineScope = scope ?: viewModelScope
    private val _state = MutableStateFlow(UiState(server = storage.server))
    val state: StateFlow<UiState> = _state.asStateFlow()

    private var api: MeownApi? = null
    private var socket: Job? = null
    private var active: Long? = null
    private val readSent = mutableMapOf<Long, Long>()
    private val typingSent = mutableMapOf<Long, Long>()

    init {
        storage.session?.let { start(it, storage.server) }
    }

    // ---- session ----

    /** Signs in (or up) and starts; returns the error to show, if any. */
    suspend fun signIn(server: String, username: String, password: String, signup: Boolean): String? {
        val url = normalizeServer(server) ?: return "Enter the server's address."
        val api = apiFor(url, null)
        return try {
            val s = if (signup) api.signup(username.trim(), password) else api.login(username.trim(), password)
            storage.server = url
            storage.session = s
            start(s, url)
            null
        } catch (e: CancellationException) {
            throw e
        } catch (e: ApiException) {
            e.message
        }
    }

    fun signOut() {
        val old = api
        scope.launch { old?.logout() }
        end()
    }

    /** Clears the session, e.g. when the server no longer accepts its token. */
    private fun end() {
        socket?.cancel()
        socket = null
        api = null
        active = null
        readSent.clear()
        typingSent.clear()
        storage.session = null
        _state.value = UiState(server = storage.server)
    }

    private fun start(session: Session, server: String) {
        api = apiFor(server, session.token)
        _state.value = UiState(session = session, server = server, workspaceId = storage.workspace)
        refresh()
        connect()
    }

    /** Handles an error from a request: true if it ended the session. */
    private fun failed(e: Exception): Boolean {
        if (e is ApiException.Unauthorized) {
            end()
            return true
        }
        return false
    }

    private inline fun launchApi(crossinline block: suspend (MeownApi) -> Unit) {
        val api = api ?: return
        scope.launch {
            try {
                block(api)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                failed(e)
            }
        }
    }

    // ---- conversations ----

    /** Reloads conversations, workspaces and who is online. */
    fun refresh() {
        val api = api ?: return
        _state.update { it.copy(loadingConversations = true) }
        scope.launch {
            try {
                val convs = async { api.conversations() }
                val workspaces = async { api.workspaces() }
                val online = async { runCatching { api.presence() }.getOrDefault(emptyList()) }
                val projects = async { runCatching { api.projects() }.getOrNull() }
                val list = convs.await()
                _state.update { s ->
                    s.copy(
                        conversations = list,
                        workspaces = workspaces.await(),
                        online = online.await().toSet(),
                        projects = projects.await()?.sortedBy { it.name.lowercase() } ?: s.projects,
                        unread = list.mapNotNull { c -> c.unread_count?.takeIf { it > 0 }?.let { c.id to it } }.toMap()
                            .filterKeys { it != active },
                        loadingConversations = false,
                        error = null,
                    )
                }
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!failed(e)) _state.update { it.copy(loadingConversations = false, error = e.message) }
            }
        }
    }

    private fun upsertConversation(c: Conversation) = _state.update { s ->
        val old = s.conversations.firstOrNull { it.id == c.id }
        // Events don't carry the last message; keep the one we have.
        val merged = if (c.last_message == null && old != null) c.copy(last_message = old.last_message) else c
        s.copy(conversations = sortConversations(s.conversations.filter { it.id != c.id } + merged))
    }

    /** Opens (or creates) the DM with `username`; returns its id. */
    suspend fun openDm(username: String): Long? {
        val api = api ?: return null
        return try {
            api.openDm(username.trim().removePrefix("@")).also { upsertConversation(it) }.id
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (!failed(e)) _state.update { it.copy(error = e.message) }
            null
        }
    }

    suspend fun searchUsers(q: String): List<User> = try {
        api?.searchUsers(q).orEmpty().filter { it.id != state.value.me }
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        emptyList()
    }

    fun avatarUrl(key: String) = api?.avatarUrl(key)

    // ---- workspaces, projects and tasks ----

    fun selectWorkspace(id: Long) {
        storage.workspace = id
        _state.update { it.copy(workspaceId = id) }
    }

    /** Loads a project's board, and who its tasks can be given to. */
    fun loadBoard(project: Long) {
        val p = state.value.project(project) ?: return
        loadPeople(p.workspace_id)
        launchApi { api ->
            val list = api.tasks(project)
            _state.update { s -> s.copy(tasks = s.tasks + (project to list.sortedWith(TASK_ORDER))) }
        }
    }

    private fun loadPeople(ws: Long) {
        if (ws in state.value.people) return
        launchApi { api ->
            val people = api.members(ws).filter { it.role == "owner" || it.role == "member" }.map { it.toUser() }
            _state.update { s -> s.copy(people = s.people + (ws to people)) }
        }
    }

    /**
     * Opens a task: loads it with its discussion and history, and returns the discussion's id
     * to show (null if it couldn't be loaded; the error is in [UiState.error]).
     */
    suspend fun openTask(project: Long, number: Long): TaskOpened? {
        val api = api ?: return null
        return try {
            val d = api.task(project, number)
            _state.update { s ->
                val convs = if (s.conversations.any { it.id == d.conversation.id }) s.conversations else s.conversations + d.conversation
                s.copy(conversations = convs)
            }
            upsertTask(d.task, force = true)
            state.value.project(project)?.let { loadPeople(it.workspace_id) }
            TaskOpened(d.conversation.id, d.history)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (!failed(e)) _state.update { it.copy(error = e.message) }
            null
        }
    }

    /** History of a task, newest last. */
    suspend fun taskHistory(t: Task): List<TaskEvent> = try {
        api?.task(t.project_id, t.number)?.history.orEmpty()
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        emptyList()
    }

    /** Changes a task's status, priority, assignee (a username, "" for nobody), title or body. */
    fun updateTask(t: Task, field: String, value: String) {
        // Show it right away; the server's answer (and its event) confirm it.
        val shown = when (field) {
            "status" -> t.copy(
                status = value,
                closed_at = if (value == "done" || value == "dropped") t.closed_at ?: Clock.System.now().toString() else null,
            )
            "priority" -> t.copy(priority = value)
            "assignee" -> t.copy(assignee = state.value.project(t.project_id)?.let { p -> state.value.assignees(p).firstOrNull { it.username == value } })
            "title" -> t.copy(title = value)
            "body" -> t.copy(body = value)
            else -> t
        }
        upsertTask(shown, force = true)
        launchApi { api ->
            try {
                upsertTask(api.updateTask(t.project_id, t.number, mapOf(field to value)), force = true)
            } catch (e: ApiException) {
                upsertTask(t, force = true) // put it back
                _state.update { it.copy(error = e.message) }
                throw e
            }
        }
    }

    /** Makes a task; returns its number, or the error to show. */
    suspend fun createTask(project: Long, title: String, body: String, priority: String, assignee: String): Result<Task> {
        val api = api ?: return Result.failure(ApiException.Network())
        return try {
            val t = api.createTask(project, title.trim(), body.trim(), priority, assignee)
            upsertTask(t)
            Result.success(t)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            failed(e)
            Result.failure(e)
        }
    }

    fun clearError() = _state.update { it.copy(error = null) }

    /**
     * Adds or replaces a task on its board, if that's loaded (or `force`: a task opened on its own).
     * A change older than the one we have is ignored: they can arrive out of order.
     */
    private fun upsertTask(t: Task, force: Boolean = false) = _state.update { s ->
        val list = s.tasks[t.project_id]
        if (list == null && !force) return@update s
        val old = list.orEmpty()
        if (!force && old.any { it.id == t.id && it.updated_at > t.updated_at }) return@update s
        s.copy(tasks = s.tasks + (t.project_id to (old.filter { it.id != t.id } + t).sortedWith(TASK_ORDER)))
    }

    private fun upsertProject(p: Project) = _state.update { s ->
        s.copy(projects = (s.projects.filter { it.id != p.id } + p).sortedBy { it.name.lowercase() })
    }

    fun fileUrl(path: String) = api?.abs(path)

    // ---- one conversation ----

    /** The conversation on screen, whose messages count as read as they arrive. */
    fun setActive(conv: Long?) {
        active = conv
        if (conv == null) return
        val t = state.value.threads[conv]
        if (t == null || !t.loaded || t.error != null) load(conv) else markRead(conv)
    }

    private fun load(conv: Long) {
        _state.update { it.withThread(conv) { t -> t.copy(error = null) } }
        launchApi { api ->
            try {
                val page = api.messages(conv)
                _state.update { s ->
                    s.withThread(conv) { t ->
                        val pending = t.messages.filter { it.status != SendStatus.Sent }
                        t.copy(
                            messages = page.map { it.toChat() }.mergeAll(pending),
                            loaded = true,
                            hasOlder = page.size >= PAGE,
                        )
                    }
                }
                markRead(conv)
            } catch (e: ApiException) {
                if (!failed(e)) _state.update { it.withThread(conv) { t -> t.copy(error = e.message) } }
            }
        }
    }

    fun loadOlder(conv: Long) {
        val t = state.value.threads[conv] ?: return
        if (!t.hasOlder || t.loadingOlder || !t.loaded) return
        val oldest = t.messages.firstOrNull { it.message.id != 0L }?.message?.id ?: return
        _state.update { it.withThread(conv) { t -> t.copy(loadingOlder = true) } }
        launchApi { api ->
            try {
                val page = api.messages(conv, before = oldest)
                _state.update { s ->
                    s.withThread(conv) { t ->
                        t.copy(
                            messages = page.map { it.toChat() }.mergeAll(t.messages),
                            hasOlder = page.size >= PAGE,
                            loadingOlder = false,
                        )
                    }
                }
            } catch (e: Exception) {
                _state.update { it.withThread(conv) { t -> t.copy(loadingOlder = false) } }
                throw e
            }
        }
    }

    fun send(conv: Long, body: String, replyTo: Message? = null) {
        val text = body.trim()
        if (text.isEmpty()) return
        val key = Uuid.random().toString()
        val me = state.value.me
        val pending = Message(
            id = 0, conversation_id = conv, author_id = me, body = text, client_id = key,
            created_at = Clock.System.now().toString(),
            reply_to = replyTo?.let { io.meown.api.ReplyRef(it.id, it.author_id, it.body) },
        )
        _state.update { s ->
            s.withThread(conv) { t -> t.copy(messages = t.messages + ChatMessage(key, pending, SendStatus.Sending)) }
        }
        deliver(conv, key, text, replyTo?.id)
    }

    fun retry(conv: Long, key: String) {
        val m = state.value.threads[conv]?.messages?.firstOrNull { it.key == key } ?: return
        setStatus(conv, key, SendStatus.Sending)
        deliver(conv, key, m.message.body, m.message.reply_to?.id)
    }

    /** Drops a message that failed to send. */
    fun discard(conv: Long, key: String) = _state.update { s ->
        s.withThread(conv) { t -> t.copy(messages = t.messages.filter { it.key != key || it.status == SendStatus.Sent }) }
    }

    private fun deliver(conv: Long, key: String, body: String, replyTo: Long?) {
        val api = api ?: return
        scope.launch {
            try {
                merge(api.sendMessage(conv, body, key, replyTo))
                markRead(conv)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                if (!failed(e)) setStatus(conv, key, SendStatus.Failed)
            }
        }
    }

    private fun setStatus(conv: Long, key: String, status: SendStatus) = _state.update { s ->
        s.withThread(conv) { t -> t.copy(messages = t.messages.map { if (it.key == key) it.copy(status = status) else it }) }
    }

    fun edit(id: Long, body: String) {
        val text = body.trim()
        if (text.isEmpty()) return
        launchApi { api -> applyUpdate(api.editMessage(id, text)) }
    }

    fun delete(conv: Long, id: Long) {
        launchApi { api ->
            api.deleteMessage(id)
            removeMessage(conv, id)
        }
    }

    fun toggleReaction(m: Message, emoji: String) {
        val me = state.value.me
        val on = m.reactions.none { it.emoji == emoji && me in it.user_ids }
        // Show it right away; the server's answer (or its event) confirms it.
        applyUpdate(m.copy(reactions = m.reactions.toggled(emoji, me, on)))
        launchApi { api -> applyUpdate(api.react(m.id, emoji, on)) }
    }

    /** Tells the others we're typing, at most every 3 s. */
    fun typing(conv: Long) {
        val now = Clock.System.now().toEpochMilliseconds()
        if (now - (typingSent[conv] ?: 0) < 3_000) return
        typingSent[conv] = now
        launchApi { api -> api.typing(conv) }
    }

    private fun markRead(conv: Long) {
        val s = state.value
        val newest = s.threads[conv]?.messages?.lastOrNull { it.message.id != 0L }?.message?.id
            ?: s.conversation(conv)?.last_message?.id ?: return
        _state.update { it.copy(unread = it.unread - conv) }
        if ((readSent[conv] ?: 0) >= newest) return
        readSent[conv] = newest
        launchApi { api -> api.markRead(conv, newest) }
    }

    // ---- live events ----

    private fun connect() {
        socket?.cancel()
        val api = api ?: return
        socket = scope.launch {
            var attempt = 0
            var wasUp = false
            while (isActive) {
                try {
                    api.events(
                        onOpen = {
                            _state.update { it.copy(connected = true) }
                            if (wasUp) catchUp()
                            wasUp = true
                            attempt = 0
                        },
                        onEvent = ::onEvent,
                    )
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    // A rejected token looks like any failed connection; ask the API which it was.
                    try {
                        api.me()
                    } catch (e: ApiException.Unauthorized) {
                        end()
                        return@launch
                    } catch (_: Exception) {
                    }
                }
                _state.update { it.copy(connected = false) }
                delay((250L shl attempt.coerceAtMost(5)).coerceAtMost(5_000))
                attempt++
            }
        }
    }

    /** Reconnects right away, e.g. when the app comes back to the foreground. */
    fun resume() {
        if (api == null) return
        refresh()
        if (!state.value.connected) connect()
    }

    /** After a reconnect: reload the list, and re-sync the latest page of each open conversation. */
    private fun catchUp() {
        refresh()
        for ((conv, t) in state.value.threads) {
            if (!t.loaded) continue
            launchApi { api -> reconcile(conv, api.messages(conv)) }
        }
        // Steps sent while the socket was down are missing.
        for (task in state.value.steps.keys) fetchSteps(task)
    }

    // ---- what AI agents do ----

    /** Loads an agent's steps, once. Later ones arrive as events. */
    fun loadSteps(task: Long) {
        if (task in state.value.steps) return
        _state.update { it.copy(steps = it.steps + (task to emptyMap())) }
        fetchSteps(task)
    }

    private fun fetchSteps(task: Long) = launchApi { api ->
        val got = api.agentSteps(task)
        // One that's there came as an event, so it's newer.
        _state.update { s -> s.copy(steps = s.steps + (task to got.steps.associateBy { it.seq } + s.steps[task].orEmpty())) }
    }

    private fun addSteps(e: AgentSteps) = _state.update { s ->
        // Only for tasks someone has looked at; the rest load when they're opened.
        val have = s.steps[e.task_id] ?: return@update s
        s.copy(steps = s.steps + (e.task_id to have + e.steps.associateBy { it.seq }))
    }

    /** Asks the agent to stop; its progress message says when it has. */
    fun stopAgent(task: Long) = launchApi { api -> api.stopAgent(task) }

    /** Applies the server's latest page: new and edited messages, and deletes within it. */
    private fun reconcile(conv: Long, page: List<Message>) = _state.update { s ->
        s.withThread(conv) { t ->
            val from = page.firstOrNull()?.id ?: Long.MAX_VALUE
            val ids = page.map { it.id }.toSet()
            val newestKnown = t.messages.lastOrNull { it.message.id != 0L }?.message?.id ?: 0
            if (page.size >= PAGE && from > newestKnown) {
                // Missed more than a page: start over from the latest one.
                t.copy(messages = page.map { it.toChat() }.mergeAll(t.messages.filter { it.status != SendStatus.Sent }), hasOlder = true)
            } else {
                val kept = t.messages.filter { it.message.id == 0L || it.message.id < from || it.message.id in ids }
                t.copy(messages = page.map { it.toChat() }.mergeAll(kept))
            }
        }
    }

    internal fun onEvent(e: Event) {
        when (e) {
            is Event.MessageCreated -> {
                merge(e.message)
                val mine = e.message.author_id == state.value.me
                if (e.message.conversation_id == active) {
                    markRead(e.message.conversation_id)
                } else if (!mine) {
                    _state.update { s -> s.copy(unread = s.unread + (e.message.conversation_id to (s.unread[e.message.conversation_id] ?: 0) + 1)) }
                }
            }
            is Event.MessageUpdated -> applyUpdate(e.message)
            is Event.MessageDeleted -> removeMessage(e.conversationId, e.id)
            is Event.ConversationChanged -> upsertConversation(e.conversation)
            is Event.WorkspaceJoined -> _state.update { s -> s.copy(workspaces = s.workspaces.filter { it.id != e.workspace.id } + e.workspace) }
            is Event.WorkspaceLeft -> _state.update { s ->
                val gone = s.conversations.filter { it.workspace_id == e.workspaceId }.map { it.id }.toSet()
                s.copy(
                    workspaces = s.workspaces.filter { it.id != e.workspaceId },
                    conversations = s.conversations.filter { it.id !in gone },
                    threads = s.threads - gone,
                    unread = s.unread - gone,
                )
            }
            is Event.TaskUpdated -> upsertTask(e.task)
            is Event.ProjectUpdated -> upsertProject(e.project)
            is Event.UserUpdated -> _state.update { s ->
                fun List<User>.fix() = map { if (it.id == e.user.id) e.user else it }
                s.copy(
                    session = s.session?.let { if (it.user.id == e.user.id) it.copy(user = e.user) else it },
                    conversations = s.conversations.map { it.copy(members = it.members.fix(), former_members = it.former_members.fix()) },
                )
            }
            is Event.AgentStepsChanged -> addSteps(e.steps)
            is Event.Typing -> setTyping(e.conversationId, e.userId)
            is Event.PresenceChanged -> _state.update { s -> s.copy(online = if (e.online) s.online + e.userId else s.online - e.userId) }
            is Event.Read -> {
                // Read on another device: clear the badge if that covers the newest message.
                val newest = state.value.conversation(e.conversationId)?.last_message?.id
                if (newest == null || newest <= e.lastReadId) _state.update { it.copy(unread = it.unread - e.conversationId) }
                readSent[e.conversationId] = maxOf(readSent[e.conversationId] ?: 0, e.lastReadId)
            }
        }
    }

    /** A new message, or ours coming back from the server: add it, or replace the pending copy. */
    private fun merge(m: Message) = _state.update { s ->
        // Whoever sent it stopped typing.
        val typing = s.typing[m.conversation_id]?.let { s.typing + (m.conversation_id to it - m.author_id) } ?: s.typing
        val conv = s.conversations.firstOrNull { it.id == m.conversation_id }
        val convs = if (conv != null && (conv.last_message?.id ?: 0) <= m.id) {
            sortConversations(s.conversations.map { if (it.id == m.conversation_id) it.copy(last_message = m) else it })
        } else s.conversations
        val next = s.copy(typing = typing, conversations = convs)
        // Only keep messages for conversations that were opened; the rest load when they are.
        if (m.conversation_id !in s.threads) next
        else next.withThread(m.conversation_id) { t -> t.copy(messages = listOf(m.toChat()).mergeAll(t.messages)) }
    }

    private fun applyUpdate(m: Message) = _state.update { s ->
        val convs = s.conversations.map { c -> if (c.last_message?.id == m.id) c.copy(last_message = m) else c }
        s.copy(conversations = convs).withThread(m.conversation_id) { t ->
            t.copy(messages = t.messages.map { if (it.message.id == m.id) it.copy(message = m) else it })
        }
    }

    private fun removeMessage(conv: Long, id: Long) = _state.update { s ->
        s.withThread(conv) { t -> t.copy(messages = t.messages.filter { it.message.id != id }) }
    }

    private fun setTyping(conv: Long, user: Long) {
        if (user == state.value.me) return
        val until = Clock.System.now().toEpochMilliseconds() + TYPING_MS
        _state.update { s -> s.copy(typing = s.typing + (conv to (s.typing[conv].orEmpty() + (user to until)))) }
        scope.launch {
            delay(TYPING_MS)
            val now = Clock.System.now().toEpochMilliseconds()
            _state.update { s ->
                val left = s.typing[conv].orEmpty().filterValues { it > now }
                s.copy(typing = if (left.isEmpty()) s.typing - conv else s.typing + (conv to left))
            }
        }
    }

    companion object {
        const val PAGE = 50

        /** Open tasks by priority then age, like the server sends them; closed ones after, latest first. */
        private val TASK_ORDER = Comparator<Task> { a, b ->
            val rank = { t: Task -> listOf("high", "normal", "low").indexOf(t.priority) }
            when {
                a.closed_at != null && b.closed_at != null -> b.closed_at.compareTo(a.closed_at)
                (a.closed_at != null) != (b.closed_at != null) -> if (a.closed_at == null) -1 else 1
                rank(a) != rank(b) -> rank(a) - rank(b)
                else -> a.id.compareTo(b.id)
            }
        }
        private const val TYPING_MS = 5_000L

        /** "chat.example.com" -> "https://chat.example.com"; null when empty. */
        fun normalizeServer(input: String): String? {
            val s = input.trim().trimEnd('/')
            if (s.isEmpty()) return null
            return if (s.startsWith("http://") || s.startsWith("https://")) s else "https://$s"
        }
    }
}

private fun Message.toChat() = ChatMessage(key = client_id ?: "m$id", message = this)

private fun UiState.withThread(conv: Long, f: (Thread) -> Thread) =
    copy(threads = threads + (conv to f(threads[conv] ?: Thread())))

/** Newest activity first, like the server sends them. */
private fun sortConversations(list: List<Conversation>) =
    list.sortedByDescending { it.last_message?.id ?: 0 }

/**
 * Merges server messages into `existing`: a message replaces the one with its id, or the pending
 * one with its client_id. Sent messages are kept in id order, pending ones after them.
 */
internal fun List<ChatMessage>.mergeAll(existing: List<ChatMessage>): List<ChatMessage> {
    val byKey = LinkedHashMap<String, ChatMessage>()
    for (m in existing) byKey[m.key] = m
    val keyOfId = existing.filter { it.message.id != 0L }.associate { it.message.id to it.key }
    for (m in this) {
        val key = keyOfId[m.message.id] ?: m.message.client_id?.takeIf { it in byKey } ?: m.key
        byKey[key] = m.copy(key = key)
    }
    val (sent, pending) = byKey.values.partition { it.status == SendStatus.Sent && it.message.id != 0L }
    return sent.sortedBy { it.message.id } + pending
}

private fun List<Reaction>.toggled(emoji: String, me: Long, on: Boolean): List<Reaction> {
    val i = indexOfFirst { it.emoji == emoji }
    return when {
        on && i < 0 -> this + Reaction(emoji, listOf(me))
        on -> mapIndexed { j, r -> if (j == i && me !in r.user_ids) r.copy(user_ids = r.user_ids + me) else r }
        i < 0 -> this
        else -> mapIndexed { j, r -> if (j == i) r.copy(user_ids = r.user_ids - me) else r }.filter { it.user_ids.isNotEmpty() }
    }
}
