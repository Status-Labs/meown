package io.meown.ui

import androidx.compose.foundation.ExperimentalFoundationApi
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.text.input.TextFieldLineLimits
import androidx.compose.foundation.text.input.rememberTextFieldState
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalBottomSheet
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.OutlinedTextFieldDefaults
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.meown.api.Task
import io.meown.api.TaskEvent
import io.meown.api.User
import io.meown.state.AppStore
import io.meown.state.UiState
import kotlinx.coroutines.launch

/** Task statuses and their names, in board order (dropped shows under Done). */
val STATUSES = listOf("todo" to "To do", "doing" to "Doing", "blocked" to "Blocked", "done" to "Done", "dropped" to "Dropped")
val PRIORITIES = listOf("high" to "High", "normal" to "Normal", "low" to "Low")

fun label(list: List<Pair<String, String>>, value: String) = list.firstOrNull { it.first == value }?.second ?: value

/** A project's tasks, one status at a time: the web board's columns, as tabs. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun BoardScreen(store: AppStore, state: UiState, projectId: Long, back: () -> Unit, openTask: (Task) -> Unit) {
    val project = state.project(projectId)
    val tasks = state.tasks[projectId]
    var tab by rememberSaveable { mutableStateOf("todo") }
    var mine by rememberSaveable { mutableStateOf(false) }
    var moving by remember { mutableStateOf<Task?>(null) }
    var creating by remember { mutableStateOf(false) }
    LaunchedEffect(projectId) { store.loadBoard(projectId) }

    fun inTab(t: Task, status: String) = t.status == status || (status == "done" && t.status == "dropped")
    val visible = tasks.orEmpty().filter { !mine || it.assignee?.id == state.me }

    Scaffold(
        containerColor = tokens.background,
        topBar = {
            TopAppBar(
                navigationIcon = { IconButton(onClick = back) { Text("←", fontSize = 22.sp) } },
                title = {
                    Column {
                        Text(project?.name.orEmpty(), style = MaterialTheme.typography.titleMedium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(project?.key.orEmpty(), style = monoSmall())
                    }
                },
                actions = {
                    Text(
                        "Mine",
                        color = if (mine) tokens.background else tokens.foreground,
                        style = MaterialTheme.typography.bodyMedium,
                        modifier = Modifier.padding(end = 12.dp)
                            .then(if (mine) Modifier.background(tokens.foreground) else Modifier.border(1.dp, tokens.border))
                            .clickable { mine = !mine }
                            .padding(horizontal = 12.dp, vertical = 6.dp),
                    )
                },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = tokens.background, titleContentColor = tokens.foreground),
            )
        },
        floatingActionButton = {
            FloatingActionButton(
                onClick = { creating = true },
                shape = RectangleShape,
                containerColor = tokens.foreground,
                contentColor = tokens.background,
            ) { Text("+", fontSize = 24.sp) }
        },
    ) { pad ->
        Column(Modifier.padding(pad).fillMaxSize()) {
            Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 8.dp)) {
                for ((status, name) in STATUSES.take(4)) {
                    val on = status == tab
                    Column(
                        Modifier.clickable { tab = status }.padding(horizontal = 10.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Row(Modifier.padding(vertical = 12.dp), horizontalArrangement = Arrangement.spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically) {
                            Text(name, color = if (on) tokens.foreground else tokens.muted, fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal)
                            Text(visible.count { inTab(it, status) }.toString(), style = monoSmall())
                        }
                        Box(Modifier.height(2.dp).fillMaxWidth().background(if (on) tokens.foreground else tokens.background))
                    }
                }
            }
            HorizontalDivider(color = tokens.border)
            PullToRefreshBox(isRefreshing = false, onRefresh = { store.loadBoard(projectId) }, modifier = Modifier.fillMaxSize()) {
                val shown = visible.filter { inTab(it, tab) }
                when {
                    tasks == null -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                        CircularProgressIndicator(Modifier.size(24.dp), color = tokens.muted, strokeWidth = 2.dp)
                    }
                    else -> LazyColumn(Modifier.fillMaxSize(), contentPadding = androidx.compose.foundation.layout.PaddingValues(12.dp)) {
                        if (shown.isEmpty()) item {
                            Text(
                                if (mine) "Nothing of yours here." else "No tasks here.",
                                color = tokens.muted,
                                modifier = Modifier.padding(top = 48.dp).fillMaxWidth(),
                                textAlign = androidx.compose.ui.text.style.TextAlign.Center,
                            )
                        }
                        items(shown, key = { it.id }) { t ->
                            TaskCard(store, state, t, onClick = { openTask(t) }, onLongClick = { moving = t })
                        }
                        item { Spacer(Modifier.height(88.dp)) }
                    }
                }
            }
        }
    }

    moving?.let { t ->
        ChoiceSheet("Move ${t.ref} to", STATUSES, t.status, onDismiss = { moving = null }) {
            store.updateTask(t, "status", it)
            moving = null
        }
    }
    if (creating && project != null) {
        NewTaskSheet(store, state, projectId, onDismiss = { creating = false }) { t ->
            creating = false
            tab = t.status
        }
    }
}

@OptIn(ExperimentalFoundationApi::class)
@Composable
private fun TaskCard(store: AppStore, state: UiState, t: Task, onClick: () -> Unit, onLongClick: () -> Unit) {
    val closed = t.closed_at != null
    val unread = state.unread[t.conversation_id] ?: 0
    val tag = when {
        t.status == "dropped" -> "Dropped"
        t.priority == "normal" || closed -> null
        else -> label(PRIORITIES, t.priority)
    }
    Column(
        Modifier.fillMaxWidth().padding(bottom = 8.dp).border(1.dp, tokens.border).background(tokens.surface)
            .combinedClickable(onClick = onClick, onLongClick = onLongClick).padding(12.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            t.title,
            color = if (closed) tokens.muted else tokens.foreground,
            fontWeight = FontWeight.Medium,
            maxLines = 3,
            overflow = TextOverflow.Ellipsis,
        )
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(t.ref, style = monoSmall())
            tag?.let { PriorityPill(it) }
            Spacer(Modifier.weight(1f))
            if (unread > 0) Badge(unread)
            t.assignee?.let { Avatar(it, it.avatar?.let(store::avatarUrl), size = 24.dp) }
        }
    }
}

@Composable
private fun PriorityPill(text: String) {
    val high = text == "High"
    Text(
        text,
        style = monoSmall().copy(color = if (high) tokens.brandForeground else tokens.muted),
        modifier = Modifier.then(if (high) Modifier.background(tokens.brand) else Modifier.border(1.dp, tokens.border))
            .padding(horizontal = 5.dp, vertical = 1.dp),
    )
}

/** Picks one of `options` (value to name); the current one is marked. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ChoiceSheet(title: String, options: List<Pair<String, String>>, current: String, onDismiss: () -> Unit, pick: (String) -> Unit) {
    ModalBottomSheet(onDismissRequest = onDismiss, containerColor = tokens.surface, shape = RectangleShape) {
        Column(Modifier.fillMaxWidth().navigationBarsPadding().padding(bottom = 16.dp)) {
            Text(title, style = monoSmall().copy(letterSpacing = 1.sp), modifier = Modifier.padding(horizontal = 20.dp, vertical = 8.dp))
            for ((value, name) in options) {
                val on = value == current
                Row(
                    Modifier.fillMaxWidth().clickable { pick(value) }.padding(horizontal = 20.dp, vertical = 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(name, fontWeight = if (on) FontWeight.SemiBold else FontWeight.Normal, modifier = Modifier.weight(1f))
                    if (on) Text("✓", color = tokens.foreground)
                }
            }
        }
    }
}

/** "Nobody" and the people and agents a project's tasks can go to, by username. */
private fun assigneeOptions(state: UiState, projectId: Long, current: User?): List<Pair<String, String>> {
    val p = state.project(projectId) ?: return listOf("" to "Nobody")
    val people = state.assignees(p).toMutableList()
    // Someone who left still shows on their task.
    if (current != null && people.none { it.id == current.id }) people += current
    return listOf("" to "Nobody") + people.map { it.username to if (it.bot) "${it.name} (agent)" else it.name }
}

@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun NewTaskSheet(store: AppStore, state: UiState, projectId: Long, onDismiss: () -> Unit, created: (Task) -> Unit) {
    val title = rememberTextFieldState()
    val body = rememberTextFieldState()
    var priority by remember { mutableStateOf("normal") }
    var assignee by remember { mutableStateOf("") }
    var picking by remember { mutableStateOf<String?>(null) }
    var busy by remember { mutableStateOf(false) }
    var error by remember { mutableStateOf<String?>(null) }
    val scope = rememberCoroutineScope()
    val options = assigneeOptions(state, projectId, null)

    ModalBottomSheet(onDismissRequest = onDismiss, containerColor = tokens.surface, shape = RectangleShape) {
        Column(
            Modifier.fillMaxWidth().imePadding().navigationBarsPadding().padding(horizontal = 20.dp).padding(bottom = 20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Text("New task", style = MaterialTheme.typography.titleMedium)
            Field(title, "Title", placeholder = "What done looks like", modifier = Modifier.fillMaxWidth())
            OutlinedTextField(
                state = body,
                label = { Text("Description (optional)") },
                lineLimits = TextFieldLineLimits.MultiLine(minHeightInLines = 3, maxHeightInLines = 8),
                shape = RectangleShape,
                colors = OutlinedTextFieldDefaults.colors(
                    focusedBorderColor = tokens.foreground, unfocusedBorderColor = tokens.borderStrong,
                    focusedLabelColor = tokens.foreground, unfocusedLabelColor = tokens.muted, cursorColor = tokens.foreground,
                ),
                modifier = Modifier.fillMaxWidth(),
            )
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                FieldChip("Priority", label(PRIORITIES, priority)) { picking = "priority" }
                FieldChip("Assigned to", options.firstOrNull { it.first == assignee }?.second ?: "Nobody") { picking = "assignee" }
            }
            error?.let { Text(it, color = tokens.destructive) }
            PrimaryButton(
                "Create task",
                enabled = !busy && title.text.isNotBlank(),
                modifier = Modifier.fillMaxWidth(),
                onClick = {
                    busy = true
                    error = null
                    scope.launch {
                        store.createTask(projectId, title.text.toString(), body.text.toString(), priority, assignee)
                            .onSuccess(created)
                            .onFailure { error = it.message }
                        busy = false
                    }
                },
            )
        }
    }
    when (picking) {
        "priority" -> ChoiceSheet("Priority", PRIORITIES, priority, { picking = null }) { priority = it; picking = null }
        "assignee" -> ChoiceSheet("Assigned to", options, assignee, { picking = null }) { assignee = it; picking = null }
    }
}

/** A labeled value that opens a picker when tapped. */
@Composable
fun FieldChip(name: String, value: String, onClick: () -> Unit) {
    Column(
        Modifier.border(1.dp, tokens.border).clickable(onClick = onClick).padding(horizontal = 10.dp, vertical = 6.dp),
    ) {
        Text(name, style = monoSmall())
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
            Text(value, style = MaterialTheme.typography.bodyMedium, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text("▾", color = tokens.muted, fontSize = 12.sp)
        }
    }
}

/**
 * A task's details above its discussion: title, description, and status, assignee and priority
 * to change (the web's task panel). The description and history fold away.
 */
@Composable
fun TaskHeader(store: AppStore, state: UiState, t: Task) {
    var open by rememberSaveable(t.id) { mutableStateOf(false) }
    var picking by remember { mutableStateOf<String?>(null) }
    var history by remember(t.id) { mutableStateOf<List<TaskEvent>>(emptyList()) }
    val options = assigneeOptions(state, t.project_id, t.assignee)
    LaunchedEffect(t.id, t.updated_at, open) { if (open) history = store.taskHistory(t) }

    Column(Modifier.fillMaxWidth().background(tokens.surface).padding(horizontal = 16.dp, vertical = 10.dp)) {
        Row(Modifier.fillMaxWidth().clickable { open = !open }, verticalAlignment = Alignment.Top) {
            Text(
                t.title,
                style = MaterialTheme.typography.titleMedium,
                color = if (t.closed_at != null) tokens.muted else tokens.foreground,
                maxLines = if (open) Int.MAX_VALUE else 2,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            Text(if (open) "▴" else "▾", color = tokens.muted, modifier = Modifier.padding(start = 8.dp))
        }
        Row(
            Modifier.padding(top = 8.dp).horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            FieldChip("Status", label(STATUSES, t.status)) { picking = "status" }
            FieldChip("Assigned to", t.assignee?.name ?: "Nobody") { picking = "assignee" }
            FieldChip("Priority", label(PRIORITIES, t.priority)) { picking = "priority" }
        }
        if (open) {
            if (t.body.isNotEmpty()) {
                Text(t.body, modifier = Modifier.padding(top = 10.dp).heightIn(max = 240.dp))
            }
            Column(Modifier.padding(top = 10.dp), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                Text("${day(t.created_at)} · ${t.created_by.name} created it", style = monoSmall())
                for (h in history) Text("${day(h.created_at)} · ${h.actor.name} ${describe(h.change)}", style = monoSmall())
            }
        }
    }
    HorizontalDivider(color = tokens.border)

    when (picking) {
        "status" -> ChoiceSheet("Status", STATUSES, t.status, { picking = null }) { store.updateTask(t, "status", it); picking = null }
        "priority" -> ChoiceSheet("Priority", PRIORITIES, t.priority, { picking = null }) { store.updateTask(t, "priority", it); picking = null }
        "assignee" -> ChoiceSheet("Assigned to", options, t.assignee?.username.orEmpty(), { picking = null }) {
            store.updateTask(t, "assignee", it)
            picking = null
        }
    }
}

/** "Dec 31 14:05" */
private fun day(iso: String): String = localTime(iso)?.let { "${dayLabel(it.date).substringAfter(", ")} ${clock(it)}" } ?: ""

/** "moved it to Doing", for the history, like the web. */
private fun describe(change: Map<String, List<String?>>): String = change.map { (field, values) ->
    val new = values.getOrNull(1).orEmpty()
    when (field) {
        "status" -> "moved it to ${label(STATUSES, new)}"
        "priority" -> "set the priority to ${label(PRIORITIES, new)}"
        "assignee" -> if (new.isEmpty()) "unassigned it" else "gave it to @$new"
        "title" -> "renamed it to “$new”"
        else -> "changed the description"
    }
}.joinToString(", ")
