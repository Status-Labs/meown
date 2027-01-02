package io.meown.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import io.meown.api.AgentStep
import io.meown.api.Work
import io.meown.state.AppStore
import io.meown.state.UiState

/** Under an agent's progress message: a button to stop it, and what it's doing step by step. */
@Composable
fun WorkPanel(store: AppStore, state: UiState, work: Work) {
    val task = work.task_id
    // Open while it works, so you can follow along; closed once it's done.
    var open by rememberSaveable(task) { mutableStateOf(work.active) }
    LaunchedEffect(open, task) { if (open) store.loadSteps(task) }

    Column(Modifier.padding(top = 4.dp).fillMaxWidth()) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            if (work.active) {
                val stopping = work.stopping
                Text(
                    if (stopping) "Stopping…" else "Stop",
                    style = MaterialTheme.typography.labelMedium,
                    color = if (stopping) tokens.muted else tokens.destructive,
                    modifier = Modifier
                        .border(1.dp, if (stopping) tokens.border else tokens.destructive)
                        .then(if (stopping) Modifier else Modifier.clickable { store.stopAgent(task) })
                        .padding(horizontal = 10.dp, vertical = 4.dp),
                )
            }
            Text(
                if (open) "Hide steps" else "Show steps",
                style = MaterialTheme.typography.labelMedium,
                color = tokens.muted,
                modifier = Modifier.clickable { open = !open }.padding(vertical = 4.dp, horizontal = 2.dp),
            )
        }
        if (!open) return@Column
        val steps = state.steps[task]?.values?.sortedBy { it.seq }.orEmpty()
        Column(
            Modifier.padding(top = 4.dp).fillMaxWidth().border(1.dp, tokens.border).background(tokens.subtle)
                .heightIn(max = 420.dp).verticalScroll(rememberScrollState()).padding(8.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (steps.isEmpty()) {
                Text(
                    if (work.active) "Nothing yet." else "No steps were recorded.",
                    color = tokens.muted,
                    style = MaterialTheme.typography.bodySmall,
                )
            }
            for (s in steps) StepRow(s)
        }
    }
}

@Composable
private fun StepRow(s: AgentStep) {
    if (s.kind != "tool") {
        Column {
            if (s.kind == "thought") Text("THINKING", style = monoSmall())
            Text(
                s.output.trim(),
                style = MaterialTheme.typography.bodySmall,
                color = if (s.kind == "thought") tokens.muted else tokens.foreground,
            )
        }
        return
    }
    var open by rememberSaveable(s.seq) { mutableStateOf(false) }
    val failed = s.status == "failed"
    val mark = when (s.status) {
        "completed" -> "✓"
        "failed" -> "✗"
        else -> "…"
    }
    Column {
        Row(
            Modifier.fillMaxWidth().clickable { open = !open },
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            Text(mark, style = monoSmall().copy(color = if (failed) tokens.destructive else tokens.foreground), modifier = Modifier.width(12.dp))
            Text(
                s.title.ifEmpty { s.input },
                style = MaterialTheme.typography.bodySmall,
                fontWeight = FontWeight.Medium,
                color = if (failed) tokens.destructive else tokens.foreground,
                maxLines = if (open) Int.MAX_VALUE else 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
        }
        if (open) {
            for ((text, color) in listOf(s.input to tokens.foreground, s.output to tokens.muted)) {
                if (text.isEmpty()) continue
                Text(
                    text.trimEnd(),
                    style = monoSmall().copy(color = color),
                    softWrap = false,
                    modifier = Modifier.padding(start = 18.dp, top = 4.dp).fillMaxWidth()
                        .background(tokens.background).horizontalScroll(rememberScrollState()).padding(6.dp),
                )
            }
        }
    }
}

