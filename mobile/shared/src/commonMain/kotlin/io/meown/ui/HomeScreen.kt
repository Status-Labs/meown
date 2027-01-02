package io.meown.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.FloatingActionButton
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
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
import androidx.compose.runtime.snapshotFlow
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.input.rememberTextFieldState
import kotlinx.coroutines.flow.collectLatest
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.RectangleShape
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.meown.api.Conversation
import io.meown.api.Project
import androidx.compose.material3.ModalBottomSheet
import io.meown.api.User
import io.meown.state.AppStore
import io.meown.state.UiState
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

/**
 * Home: one workspace at a time, like its section of the web sidebar (channels, then projects),
 * with the direct messages, which belong to no workspace, below. The name at the top switches.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun HomeScreen(store: AppStore, state: UiState, open: (Long) -> Unit, openBoard: (Long) -> Unit) {
    var newDm by remember { mutableStateOf(false) }
    var menu by remember { mutableStateOf(false) }
    var switching by remember { mutableStateOf(false) }
    val me = state.session?.user
    val ws = state.currentWorkspace
    val channels = ws?.let { state.channels(it.id) }.orEmpty()
    val projects = ws?.let { state.projects(it.id) }.orEmpty()
    val dms = state.conversations.filter { it.isDm }
    // News in a workspace you aren't looking at.
    val elsewhere = state.workspaces.any { it.id != ws?.id && state.unread(it) > 0 }

    Scaffold(
        containerColor = tokens.background,
        topBar = {
            TopAppBar(
                title = {
                    Column(
                        Modifier.then(if (state.workspaces.size > 1) Modifier.clickable { switching = true } else Modifier),
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            Text(
                                ws?.name ?: "Meown",
                                style = MaterialTheme.typography.titleLarge,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false),
                            )
                            if (state.workspaces.size > 1) {
                                Text("▾", color = tokens.muted, fontSize = 16.sp)
                                if (elsewhere) Box(Modifier.size(7.dp).clip(CircleShape).background(tokens.brand))
                            }
                        }
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            Box(Modifier.size(6.dp).clip(CircleShape).background(if (state.connected) tokens.brand else tokens.borderStrong))
                            Text(if (state.connected) (me?.username ?: "") else "Connecting…", style = monoSmall())
                        }
                    }
                },
                actions = {
                    Box {
                        Box(Modifier.padding(end = 12.dp).clickable { menu = true }) {
                            Avatar(me, me?.avatar?.let(store::avatarUrl), size = 32.dp)
                        }
                        DropdownMenu(menu, { menu = false }, shape = RectangleShape, containerColor = tokens.surface) {
                            DropdownMenuItem(text = { Text(state.server, color = tokens.muted, style = monoSmall()) }, onClick = {}, enabled = false)
                            DropdownMenuItem(text = { Text("Sign out") }, onClick = { menu = false; store.signOut() })
                        }
                    }
                },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = tokens.background, titleContentColor = tokens.foreground),
            )
        },
        floatingActionButton = {
            FloatingActionButton(
                onClick = { newDm = true },
                shape = RectangleShape,
                containerColor = tokens.foreground,
                contentColor = tokens.background,
            ) { Text("+", fontSize = 24.sp) }
        },
    ) { pad ->
        Column(Modifier.padding(pad).fillMaxSize()) {
            HorizontalDivider(color = tokens.border)
            PullToRefreshBox(
                isRefreshing = state.loadingConversations && state.conversations.isNotEmpty(),
                onRefresh = store::refresh,
                modifier = Modifier.fillMaxSize(),
            ) {
                when {
                    state.conversations.isEmpty() && state.loadingConversations -> Centered("Loading…")
                    state.conversations.isEmpty() && state.error != null -> Centered(state.error)
                    else -> LazyColumn(Modifier.fillMaxSize()) {
                        if (ws != null) {
                            item(key = "h-channels") {
                                SectionHeader("Channels", ws.role.takeIf { it == "guest" })
                            }
                            if (channels.isEmpty()) item(key = "no-channels") { Empty("No channels you can see yet.") }
                            items(channels, key = { it.id }) { c -> ChannelRow(state, c) { open(c.id) } }
                            if (projects.isNotEmpty()) {
                                item(key = "h-projects") { SectionHeader("Projects") }
                                items(projects, key = { "p${it.id}" }) { p -> ProjectRow(state, p) { openBoard(p.id) } }
                            }
                        }
                        item(key = "h-dms") { SectionHeader("Direct messages") }
                        if (dms.isEmpty()) item(key = "no-dms") { Empty("No DMs yet. Tap + to write to someone.") }
                        items(dms, key = { it.id }) { c -> ConversationRow(store, state, c, showWorkspace = false) { open(c.id) } }
                        item(key = "end") { Spacer(Modifier.height(88.dp)) }
                    }
                }
            }
        }
    }

    if (switching) {
        WorkspaceSheet(state, onDismiss = { switching = false }) {
            store.selectWorkspace(it)
            switching = false
        }
    }
    if (newDm) {
        NewDmDialog(store, onDismiss = { newDm = false }) { id ->
            newDm = false
            open(id)
        }
    }
}

@Composable
private fun SectionHeader(text: String, pill: String? = null) {
    Row(
        Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 18.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(text.uppercase(), style = monoSmall().copy(letterSpacing = 1.sp))
        pill?.let { Text(it, style = monoSmall(), modifier = Modifier.border(1.dp, tokens.border).padding(horizontal = 5.dp)) }
    }
}

@Composable
private fun Empty(text: String) {
    Text(text, color = tokens.muted, style = MaterialTheme.typography.bodyMedium, modifier = Modifier.padding(horizontal = 16.dp, vertical = 6.dp))
}

/** A compact row with a mark, a name and an unread count: channels and projects (`.conv.channel`). */
@Composable
private fun CompactRow(mark: String, name: String, unread: Int, pill: String? = null, onClick: () -> Unit) {
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 16.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Text(mark, style = monoSmall().copy(fontSize = 15.sp, color = if (unread > 0) tokens.foreground else tokens.muted), modifier = Modifier.width(20.dp))
        Text(
            name,
            fontWeight = if (unread > 0) FontWeight.SemiBold else FontWeight.Normal,
            color = if (unread > 0) tokens.foreground else tokens.foreground.copy(alpha = .85f),
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        pill?.let { Text(it, style = monoSmall(), modifier = Modifier.border(1.dp, tokens.border).padding(horizontal = 5.dp)) }
        Spacer(Modifier.weight(1f))
        if (unread > 0) Badge(unread)
    }
}

@Composable
private fun ChannelRow(state: UiState, c: Conversation, onClick: () -> Unit) =
    CompactRow(
        mark = if (c.private) "🔒" else "#",
        name = c.name.orEmpty(),
        unread = state.unread[c.id] ?: 0,
        pill = if (c.has_guests) "shared" else null,
        onClick = onClick,
    )

@Composable
private fun ProjectRow(state: UiState, p: Project, onClick: () -> Unit) =
    CompactRow(mark = "▦", name = p.name, unread = state.unread(p), pill = p.key, onClick = onClick)

/** Switches the workspace the home screen shows. */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
private fun WorkspaceSheet(state: UiState, onDismiss: () -> Unit, select: (Long) -> Unit) {
    ModalBottomSheet(onDismissRequest = onDismiss, containerColor = tokens.surface, shape = RectangleShape) {
        Column(Modifier.fillMaxWidth().padding(bottom = 24.dp)) {
            Text("Workspaces", style = monoSmall().copy(letterSpacing = 1.sp), modifier = Modifier.padding(horizontal = 20.dp, vertical = 8.dp))
            for (w in state.workspaces) {
                val on = w.id == state.currentWorkspace?.id
                val unread = state.unread(w)
                Row(
                    Modifier.fillMaxWidth()
                        .then(if (on) Modifier.background(tokens.foreground) else Modifier)
                        .clickable { select(w.id) }
                        .padding(horizontal = 20.dp, vertical = 14.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Box(
                        Modifier.size(32.dp).background(if (on) tokens.background else tokens.subtle),
                        contentAlignment = Alignment.Center,
                    ) {
                        Text(w.name.take(1).uppercase(), style = monoSmall().copy(fontSize = 14.sp, color = tokens.foreground, fontWeight = FontWeight.Medium))
                    }
                    Column(Modifier.weight(1f)) {
                        Text(w.name, color = if (on) tokens.background else tokens.foreground, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
                        Text(w.role, style = monoSmall().copy(color = if (on) tokens.background.copy(alpha = .7f) else tokens.muted))
                    }
                    if (unread > 0) Badge(unread)
                }
            }
        }
    }
}

@Composable
private fun Centered(text: String) {
    // Scrollable, so pull-to-refresh works on an empty list too.
    LazyColumn(Modifier.fillMaxSize(), horizontalAlignment = Alignment.CenterHorizontally) {
        item { Text(text, color = tokens.muted, modifier = Modifier.padding(top = 96.dp, start = 24.dp, end = 24.dp)) }
    }
}

@Composable
private fun ConversationRow(store: AppStore, state: UiState, c: Conversation, showWorkspace: Boolean, onClick: () -> Unit) {
    val me = state.me
    val unread = state.unread[c.id] ?: 0
    val last = c.last_message
    val typing = state.typing[c.id].orEmpty().keys.mapNotNull { c.user(it) }
    val preview = when {
        typing.isNotEmpty() -> "${typing.first().name} is typing…"
        last == null -> ""
        last.author_id == me -> "You: ${last.summary}"
        c.isChannel -> "${c.user(last.author_id)?.name ?: "Someone"}: ${last.summary}"
        else -> last.summary
    }
    Row(
        Modifier.fillMaxWidth().clickable(onClick = onClick).padding(horizontal = 16.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        val peer = c.peer(me)
        if (c.isChannel) {
            Box(
                Modifier.size(40.dp).clip(CircleShape).background(tokens.subtle).border(1.dp, tokens.border, CircleShape),
                contentAlignment = Alignment.Center,
            ) { Text("#", style = monoSmall().copy(fontSize = 16.sp, color = tokens.foreground)) }
        } else {
            Avatar(peer, peer?.avatar?.let(store::avatarUrl), size = 40.dp, online = peer != null && peer.id in state.online)
        }
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        c.title(me),
                        fontWeight = if (unread > 0) FontWeight.SemiBold else FontWeight.Medium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.weight(1f, fill = false),
                    )
                    if (peer?.bot == true) {
                        Spacer(Modifier.width(6.dp))
                        Tag("BOT")
                    }
                    if (showWorkspace && c.isChannel) {
                        Spacer(Modifier.width(6.dp))
                        Text(state.workspaces.firstOrNull { it.id == c.workspace_id }?.name.orEmpty(), style = monoSmall(), maxLines = 1)
                    }
                }
                Spacer(Modifier.width(8.dp))
                last?.let { Text(shortWhen(it.created_at), style = monoSmall()) }
            }
            Row(verticalAlignment = Alignment.CenterVertically) {
                Text(
                    preview,
                    color = if (unread > 0) tokens.foreground else tokens.muted,
                    fontWeight = if (unread > 0) FontWeight.Medium else FontWeight.Normal,
                    style = MaterialTheme.typography.bodyMedium,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (unread > 0) {
                    Spacer(Modifier.width(8.dp))
                    Badge(unread)
                }
            }
        }
    }
}

@Composable
private fun NewDmDialog(store: AppStore, onDismiss: () -> Unit, opened: (Long) -> Unit) {
    val q = rememberTextFieldState()
    var found by remember { mutableStateOf(emptyList<User>()) }
    val scope = rememberCoroutineScope()
    LaunchedEffect(q) {
        snapshotFlow { q.text.toString().trim().removePrefix("@") }.collectLatest { name ->
            if (name.isEmpty()) {
                found = emptyList()
                return@collectLatest
            }
            delay(200)
            found = store.searchUsers(name)
        }
    }
    AlertDialog(
        onDismissRequest = onDismiss,
        shape = RectangleShape,
        containerColor = tokens.surface,
        title = { Text("New message") },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                Field(q, "Username", modifier = Modifier.fillMaxWidth(), keyboard = KeyboardOptions(autoCorrectEnabled = false))
                for (u in found.take(6)) {
                    Row(
                        Modifier.fillMaxWidth().clickable { scope.launch { store.openDm(u.username)?.let(opened) } }.padding(vertical = 6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Avatar(u, u.avatar?.let(store::avatarUrl), size = 28.dp)
                        Column {
                            Text(u.name, fontWeight = FontWeight.Medium)
                            Text("@${u.username}", style = monoSmall())
                        }
                    }
                }
            }
        },
        confirmButton = {},
        dismissButton = { TextButton(onClick = onDismiss) { Text("Cancel", color = tokens.muted) } },
    )
}
