@file:OptIn(ExperimentalMaterial3Api::class)

package app.trickcast

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.semantics.LiveRegionMode
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.liveRegion
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import app.trickcast.engine.trickcast.Trickcast
import kotlinx.coroutines.delay

private val Amber = Color(0xFFFFB224)
private val Ink = Color(0xFF1A1200)

@Composable
fun TrickCastTheme(content: @Composable () -> Unit) {
    val dark = darkColorScheme(
        primary = Amber, onPrimary = Ink, secondaryContainer = Color(0xFF3A3222), onSecondaryContainer = Color(0xFFFFE2AE),
        background = Color(0xFF0F1115), onBackground = Color(0xFFF3F1EC), surface = Color(0xFF0F1115), onSurface = Color(0xFFF3F1EC),
        onSurfaceVariant = Color(0xFFAEB2BD), surfaceContainerLow = Color(0xFF171A20), surfaceContainer = Color(0xFF1A1E26),
        surfaceContainerHigh = Color(0xFF20252E), surfaceContainerHighest = Color(0xFF2A303B), outline = Color(0xFF6B7280),
        outlineVariant = Color(0xFF2A303B), error = Color(0xFFFF9D8A), onError = Color(0xFF3B0A00),
    )
    val light = lightColorScheme(
        primary = Color(0xFF7A5200), onPrimary = Color.White, secondaryContainer = Color(0xFFFFE2AE), onSecondaryContainer = Ink,
        background = Color(0xFFFAFAF8), onBackground = Color(0xFF17191E), surface = Color(0xFFFAFAF8), onSurface = Color(0xFF17191E),
        onSurfaceVariant = Color(0xFF555B67), surfaceContainerLow = Color.White, surfaceContainer = Color(0xFFF1F1EE),
        surfaceContainerHigh = Color(0xFFEAEAE6), surfaceContainerHighest = Color(0xFFE0E1DE), outline = Color(0xFF757B87),
        outlineVariant = Color(0xFFDDDEDA), error = Color(0xFFA3260F),
    )
    MaterialTheme(colorScheme = if (isSystemInDarkTheme()) dark else light, content = content)
}

@Composable
fun App(discovery: Discovery, actions: Actions) {
    val context = LocalContext.current
    val ended by Notice.ended.collectAsStateWithLifecycle()
    ended?.let { EndedScreen(it); return }
    val devices by discovery.devices.collectAsStateWithLifecycle()
    val state by Live.state.collectAsStateWithLifecycle()
    var chosen by remember { mutableStateOf<Device?>(null) }
    var settingsOpen by rememberSaveable { mutableStateOf(false) }
    var addOpen by rememberSaveable { mutableStateOf(false) }
    var searching by remember { mutableStateOf(true) }
    var searches by remember { mutableIntStateOf(0) }
    var noWirelessDisplay by remember { mutableStateOf(false) }
    var controls by rememberSaveable { mutableStateOf(false) }
    LaunchedEffect(state.second, state.phase) { controls = state.second && state.phase == Phase.LIVE }
    if (controls && state.second) {
        SecondScreenControls(state.device?.name.orEmpty()) { controls = false }
        return
    }
    LaunchedEffect(searches) { searching = true; delay(8000); searching = false }

    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text("TrickCast", fontWeight = FontWeight.SemiBold) },
                actions = { TextButton(onClick = { settingsOpen = true }) { Text("Settings") } },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
            )
        },
    ) { padding ->
        LazyColumn(
            Modifier.fillMaxSize().padding(padding),
            contentPadding = PaddingValues(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 32.dp),
        ) {
            if (state.error.isNotEmpty()) item { ErrorCard(state.error) }
            if (state.phase != Phase.IDLE) item { NowCasting(state) { controls = true } } else item { UpdateCard() }
            item { ScreenRow("TV remote", "Control a TV from this phone, without its own remote") { actions.openRemote() } }
            item {
                Row(Modifier.fillMaxWidth().padding(top = 12.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text("Screens nearby", Modifier.weight(1f).semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                    if (searching) {
                        CircularProgressIndicator(Modifier.padding(14.dp).size(18.dp).semantics { contentDescription = "Searching" }, strokeWidth = 2.dp)
                    } else TextButton(onClick = { discovery.restart(); searches++ }) { Text("Search again") }
                }
            }
            if (devices.isEmpty()) item {
                Text(
                    if (searching) "Looking for Chromecast, Apple TV and AirPlay screens…"
                    else "Nothing found yet. Check that the TV is on and that the phone is on the same Wi-Fi, not a guest network.",
                    Modifier.padding(vertical = 12.dp), color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
            }
            items(devices, key = { it.key + it.name }) { device ->
                ScreenRow(device.name, listOf(device.kind.label, device.model).filter { it.isNotBlank() }.joinToString("  ·  ")) { chosen = device }
            }
            item {
                Text("Other ways", Modifier.padding(top = 28.dp, bottom = 8.dp).semantics { heading() }, style = MaterialTheme.typography.titleMedium)
                ScreenRow("Any web browser", "Fire TV, consoles, laptops: open an address and type a code") { actions.mirror(Device.browser) }
                ScreenRow("Wireless display", "Miracast TVs and dongles, through Android's own screen") { noWirelessDisplay = !actions.openWirelessDisplay() }
                if (noWirelessDisplay) Text("This phone has no wireless display settings.", color = MaterialTheme.colorScheme.error)
                ScreenRow("Add by IP address", "For a TV that does not show up") { addOpen = true }
            }
        }
    }

    chosen?.let { device ->
        DeviceSheet(device, onClose = { chosen = null }, onMirror = { chosen = null; actions.mirror(device) }, onSecond = { chosen = null; actions.second(device) },
            onFile = { chosen = null; actions.playFile(device) }, onLink = { chosen = null; actions.playLink(device, it) })
    }
    if (addOpen) AddDialog(onClose = { addOpen = false }) { addOpen = false; chosen = it }
    if (settingsOpen) SettingsSheet { settingsOpen = false }
    state.codeNeeded?.let { kind -> CodeDialog(kind, state.device?.name.orEmpty()) { CastService.code(context, it) } }
}

/** All there is once the owner has ended TrickCast. */
@Composable
private fun EndedScreen(ended: Notice.Ended) {
    val context = LocalContext.current
    Scaffold { padding ->
        Column(Modifier.fillMaxSize().padding(padding).padding(28.dp), verticalArrangement = Arrangement.Center) {
            Text("TrickCast has been discontinued", Modifier.semantics { heading() }, style = MaterialTheme.typography.headlineMedium, fontWeight = FontWeight.SemiBold)
            Text(ended.message.ifEmpty { "It can no longer be used." }, Modifier.padding(top = 12.dp), style = MaterialTheme.typography.bodyLarge)
            if (ended.link.isNotEmpty()) Button(
                onClick = { runCatching { context.startActivity(android.content.Intent(android.content.Intent.ACTION_VIEW, android.net.Uri.parse(ended.link))) } },
                Modifier.padding(top = 24.dp),
            ) { Text("See what replaces it") }
        }
    }
}

@Composable
private fun ScreenRow(title: String, detail: String, onClick: () -> Unit) {
    Column(
        Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClick).heightIn(min = 64.dp).padding(vertical = 12.dp),
        verticalArrangement = Arrangement.Center,
    ) {
        Text(title, style = MaterialTheme.typography.bodyLarge, fontWeight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
        if (detail.isNotEmpty()) Text(detail, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
    }
    HorizontalDivider(color = MaterialTheme.colorScheme.outlineVariant)
}

/** Only there when there is something to install. */
@Composable
private fun UpdateCard() {
    val context = LocalContext.current
    val update by Updates.state.collectAsStateWithLifecycle()
    val text = when (update.phase) {
        Updates.Phase.AVAILABLE -> "Version ${update.version} is ready. TrickCast closes to install it, so open it again after."
        Updates.Phase.DOWNLOADING -> "Downloading the update… ${update.percent}%"
        Updates.Phase.INSTALLING -> "Installing the update…"
        Updates.Phase.FAILED -> if (update.version.isEmpty()) return else update.error
        else -> return
    }
    Row(
        Modifier.fillMaxWidth().padding(vertical = 8.dp).clip(RoundedCornerShape(14.dp))
            .background(MaterialTheme.colorScheme.surfaceContainerHigh).padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(text, Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite })
        if (update.phase == Updates.Phase.AVAILABLE) Button(onClick = { Updates.install(context) }) { Text("Update") }
        if (update.phase == Updates.Phase.FAILED) Button(onClick = { Updates.check(asked = true) }) { Text("Try again") }
    }
}

@Composable
private fun ErrorCard(text: String) {
    Row(
        Modifier.fillMaxWidth().padding(vertical = 8.dp).clip(RoundedCornerShape(14.dp))
            .background(MaterialTheme.colorScheme.surfaceContainerHigh).padding(start = 16.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(text, Modifier.weight(1f).padding(vertical = 14.dp).semantics { liveRegion = LiveRegionMode.Polite }, color = MaterialTheme.colorScheme.error)
        TextButton(onClick = { Live.state.value = CastState() }) { Text("Dismiss") }
    }
}

private val bigCode = TextStyle(fontFamily = FontFamily.Monospace, fontSize = 34.sp, fontWeight = FontWeight.SemiBold, letterSpacing = 4.sp)

/** The amber card: the one thing on screen that says "you are on air". */
@Composable
private fun NowCasting(state: CastState, onControls: () -> Unit) {
    val context = LocalContext.current
    val live = state.phase == Phase.LIVE
    val mirroring = state.media == null
    val back = if (live) Amber else MaterialTheme.colorScheme.surfaceContainerHigh
    val front = if (live) Ink else MaterialTheme.colorScheme.onSurface
    Column(Modifier.fillMaxWidth().padding(vertical = 8.dp).clip(RoundedCornerShape(20.dp)).background(back).padding(20.dp)) {
        CompositionLocalProvider(LocalContentColor provides front) {
            Text(
                when {
                    !live -> "Connecting to"
                    mirroring && state.device?.kind == Kind.BROWSER -> "Open this on the other screen"
                    state.second -> "Second screen on"
                    mirroring -> "Your screen is on"
                    else -> "Playing on"
                },
                Modifier.semantics { liveRegion = LiveRegionMode.Polite }, style = MaterialTheme.typography.bodyMedium,
            )
            if (state.address.isNotEmpty()) {
                SelectionContainer { Text(state.address, fontFamily = FontFamily.Monospace, fontSize = 20.sp, fontWeight = FontWeight.SemiBold) }
                Text("Then type this code", Modifier.padding(top = 14.dp), style = MaterialTheme.typography.bodyMedium)
                Text(state.browserCode, style = bigCode)
                Text(
                    when (state.viewers) { 0 -> "Nobody is watching yet"; 1 -> "1 screen is watching"; else -> "${state.viewers} screens are watching" },
                    style = MaterialTheme.typography.bodyMedium,
                )
            } else {
                Text(state.device?.name.orEmpty(), style = MaterialTheme.typography.headlineSmall, fontWeight = FontWeight.SemiBold)
            }
            if (!mirroring) Text(state.media.orEmpty(), Modifier.padding(top = 4.dp), maxLines = 2, overflow = TextOverflow.Ellipsis)
            if (live && mirroring && state.address.isEmpty()) {
                Text(listOf(state.picture, if (state.sound) "with sound" else "no sound").filter { it.isNotEmpty() }.joinToString(", "), style = MaterialTheme.typography.bodyMedium)
            }
            if (state.note.isNotEmpty()) Text(state.note, Modifier.padding(top = 8.dp), style = MaterialTheme.typography.bodyMedium)
            if (!live) LinearProgressIndicator(Modifier.fillMaxWidth().padding(top = 16.dp))

            if (live && state.canFill) Row(
                Modifier.fillMaxWidth().clickable(role = Role.Switch) {
                    Settings.load(context).copy(fill = !state.filling).save(context)
                    CastService.fill(context, !state.filling)
                }.heightIn(min = 64.dp).padding(top = 10.dp), verticalAlignment = Alignment.CenterVertically,
            ) {
                Column(Modifier.weight(1f).padding(end = 16.dp)) {
                    Text("Fill the TV", fontWeight = FontWeight.SemiBold)
                    Text("Trims the black sides of a full-screen video. Other apps held sideways lose their edges.", style = MaterialTheme.typography.bodyMedium)
                }
                Switch(state.filling, onCheckedChange = null, colors = SwitchDefaults.colors(checkedThumbColor = Amber, checkedTrackColor = Ink,
                    uncheckedThumbColor = Ink, uncheckedTrackColor = Color.Transparent, uncheckedBorderColor = Ink))
            }
            if (live && !mirroring && state.duration > 0) SeekBar(state, front) { CastService.seek(context, it) }
            if (live && state.device?.kind != Kind.BROWSER) {
                var volume by remember { mutableFloatStateOf(0.5f) }
                Text("TV volume", Modifier.padding(top = 12.dp), style = MaterialTheme.typography.bodyMedium)
                Slider(volume, { volume = it }, Modifier.semantics { contentDescription = "TV volume" },
                    onValueChangeFinished = { CastService.volume(context, volume.toDouble()) }, colors = onAmber(front))
            }
            Row(Modifier.padding(top = 12.dp), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                val buttons = if (live) ButtonDefaults.buttonColors(Ink, Amber) else ButtonDefaults.buttonColors()
                Button(onClick = { CastService.stop(context) }, colors = buttons) { Text(if (live) "Stop" else "Cancel") }
                if (live && state.second) OutlinedButton(onClick = onControls,
                    colors = ButtonDefaults.outlinedButtonColors(contentColor = front)) { Text("Controls") }
                if (live && !mirroring) {
                    val paused = state.playback == "PAUSED"
                    OutlinedButton(onClick = { if (paused) CastService.resume(context) else CastService.pause(context) },
                        colors = ButtonDefaults.outlinedButtonColors(contentColor = front)) { Text(if (paused) "Play" else "Pause") }
                }
            }
        }
    }
}

@Composable
private fun onAmber(front: Color) = SliderDefaults.colors(thumbColor = front, activeTrackColor = front, inactiveTrackColor = front.copy(alpha = 0.25f))

@Composable
private fun SeekBar(state: CastState, front: Color, onSeek: (Double) -> Unit) {
    var dragging by remember { mutableStateOf<Float?>(null) }
    val at = dragging ?: state.position.toFloat()
    Slider(at.coerceIn(0f, state.duration.toFloat()), { dragging = it }, Modifier.padding(top = 8.dp).semantics { contentDescription = "Position" },
        valueRange = 0f..state.duration.toFloat(), onValueChangeFinished = { dragging?.let { onSeek(it.toDouble()) }; dragging = null }, colors = onAmber(front))
    Row {
        Text(clock(at.toDouble()), Modifier.weight(1f), style = MaterialTheme.typography.bodySmall)
        Text(clock(state.duration), style = MaterialTheme.typography.bodySmall)
    }
}

private fun clock(seconds: Double): String {
    val s = seconds.toInt()
    return if (s >= 3600) "%d:%02d:%02d".format(s / 3600, s / 60 % 60, s % 60) else "%d:%02d".format(s / 60, s % 60)
}

@Composable
private fun DeviceSheet(device: Device, onClose: () -> Unit, onMirror: () -> Unit, onSecond: () -> Unit, onFile: () -> Unit, onLink: (String) -> Unit) {
    var linkOpen by remember { mutableStateOf(false) }
    var link by remember { mutableStateOf("") }
    val usable = link.trim().let { it.startsWith("http://") || it.startsWith("https://") }
    ModalBottomSheet(onDismissRequest = onClose, containerColor = MaterialTheme.colorScheme.surfaceContainer) {
        Column(Modifier.padding(horizontal = 20.dp).navigationBarsPadding().imePadding().padding(bottom = 20.dp)) {
            Text(device.name, Modifier.semantics { heading() }, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
            Text("${device.kind.label}, ${device.host}", color = MaterialTheme.colorScheme.onSurfaceVariant)
            Button(onClick = onMirror, Modifier.fillMaxWidth().padding(top = 20.dp).heightIn(min = 52.dp)) { Text("Mirror my screen") }
            FilledTonalButton(onClick = onSecond, Modifier.fillMaxWidth().padding(top = 8.dp).heightIn(min = 52.dp)) { Text("Use as a second screen") }
            Text("The TV gets its own browser for YouTube and websites, and your phone stays free. If Android asks to share your screen, " +
                "that is only for sound: just the TV page's sound is sent.",
                Modifier.padding(top = 8.dp), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            if (device.kind == Kind.CAST) {
                FilledTonalButton(onClick = onFile, Modifier.fillMaxWidth().padding(top = 8.dp).heightIn(min = 52.dp)) { Text("Play a video, photo or song") }
                if (!linkOpen) {
                    TextButton(onClick = { linkOpen = true }, Modifier.fillMaxWidth().padding(top = 4.dp).heightIn(min = 48.dp)) { Text("Play a direct video link") }
                } else {
                    OutlinedTextField(link, { link = it }, Modifier.fillMaxWidth().padding(top = 12.dp), label = { Text("Link to a video file or .m3u8") }, singleLine = true,
                        keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go),
                        keyboardActions = KeyboardActions(onGo = { if (usable) onLink(link.trim()) }))
                    Button(onClick = { onLink(link.trim()) }, Modifier.padding(top = 8.dp), enabled = usable) { Text("Play link") }
                }
            } else {
                Text("To show a video or photo here, mirror your screen and open it full screen.",
                    Modifier.padding(top = 14.dp), color = MaterialTheme.colorScheme.onSurfaceVariant)
            }
        }
    }
}

@Composable
private fun CodeDialog(kind: String, tv: String, onDone: (String) -> Unit) {
    var code by remember { mutableStateOf("") }
    val pin = kind == "pin"
    AlertDialog(
        onDismissRequest = { onDone("") },
        title = { Text(if (pin) "Type the code on $tv" else "Password for $tv") },
        text = {
            Column {
                Text(if (pin) "You only need to do this once for this TV." else "This is the AirPlay password set on the TV.")
                OutlinedTextField(code, { code = it }, Modifier.fillMaxWidth().padding(top = 16.dp), singleLine = true,
                    label = { Text(if (pin) "Code" else "Password") },
                    keyboardOptions = KeyboardOptions(keyboardType = if (pin) KeyboardType.Number else KeyboardType.Password, imeAction = ImeAction.Done),
                    keyboardActions = KeyboardActions(onDone = { if (code.isNotBlank()) onDone(code) }))
            }
        },
        confirmButton = { TextButton(onClick = { onDone(code) }, enabled = code.isNotBlank()) { Text("Connect") } },
        dismissButton = { TextButton(onClick = { onDone("") }) { Text("Cancel") } },
    )
}

@Composable
private fun AddDialog(onClose: () -> Unit, onAdd: (Device) -> Unit) {
    var address by remember { mutableStateOf("") }
    var kind by remember { mutableStateOf(Kind.CAST) }
    val host = address.trim().substringBefore(':')
    val port = address.trim().substringAfter(':', "").toIntOrNull() ?: if (kind == Kind.CAST) 8009 else 7000
    val valid = Regex("""\d{1,3}(\.\d{1,3}){3}""").matches(host) && host.split('.').all { it.toInt() < 256 } && port in 1..65535
    AlertDialog(
        onDismissRequest = onClose,
        title = { Text("Add by IP address") },
        text = {
            Column {
                Text("The TV shows its address in its network settings.")
                OutlinedTextField(address, { address = it }, Modifier.fillMaxWidth().padding(top = 16.dp), singleLine = true,
                    label = { Text("Address, like 192.168.1.50") }, keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri))
                Row(Modifier.padding(top = 12.dp), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    for (option in listOf(Kind.CAST, Kind.AIRPLAY)) FilterChip(kind == option, { kind = option }, { Text(option.label) })
                }
            }
        },
        confirmButton = { TextButton(onClick = { onAdd(Device(kind, host, host, port)) }, enabled = valid) { Text("Continue") } },
        dismissButton = { TextButton(onClick = onClose) { Text("Cancel") } },
    )
}

@Composable
private fun SettingsSheet(onClose: () -> Unit) {
    val context = LocalContext.current
    var settings by remember { mutableStateOf(Settings.load(context)) }
    var forgotten by remember { mutableStateOf(false) }
    fun change(new: Settings) { settings = new; new.save(context) }
    ModalBottomSheet(onDismissRequest = onClose, containerColor = MaterialTheme.colorScheme.surfaceContainer) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).navigationBarsPadding().padding(bottom = 20.dp)) {
            Text("Settings", Modifier.semantics { heading() }, style = MaterialTheme.typography.titleLarge, fontWeight = FontWeight.SemiBold)
            Text("Changes apply the next time you connect.", color = MaterialTheme.colorScheme.onSurfaceVariant)
            Toggle("Full HD picture", "1080p. Turn off for 720p on weak Wi-Fi.", settings.fullHd) { change(settings.copy(fullHd = it)) }
            Toggle("Fill the TV", "Trims the black sides of a full-screen video held sideways. You can also change it while mirroring.", settings.fill) {
                change(settings.copy(fill = it))
                if (Live.state.value.canFill) CastService.fill(context, it)
            }
            Toggle("Send sound", "Some apps, such as Netflix and Spotify, do not allow it.", settings.sound) { change(settings.copy(sound = it)) }
            Toggle("Smoother motion", "60 frames a second. Uses more battery and Wi-Fi.", settings.smooth) { change(settings.copy(smooth = it)) }
            Toggle("Sharper Chromecast picture", "Sends H.264. Turn off if the TV stays black.", settings.sharpCast) { change(settings.copy(sharpCast = it)) }
            Toggle("Other Apple TV sound", "Try this if an Apple TV shows the picture but plays no sound.", settings.olderSound) { change(settings.copy(olderSound = it)) }
            TextButton(onClick = { runCatching { Trickcast.forgetPairings(CastService.pairings(context).path) }; forgotten = true },
                Modifier.padding(top = 8.dp), enabled = !forgotten) { Text(if (forgotten) "AirPlay pairings forgotten" else "Forget AirPlay pairings") }
            val update by Updates.state.collectAsStateWithLifecycle()
            Row(verticalAlignment = Alignment.CenterVertically) {
                TextButton(onClick = { Updates.check(asked = true) }, enabled = update.phase !in Updates.busy) { Text("Check for updates") }
                Text(
                    when (update.phase) {
                        Updates.Phase.CHECKING -> "Checking…"
                        Updates.Phase.NONE -> "You have the newest version."
                        Updates.Phase.AVAILABLE -> "Version ${update.version} is ready."
                        Updates.Phase.FAILED -> update.error
                        else -> ""
                    },
                    Modifier.weight(1f).semantics { liveRegion = LiveRegionMode.Polite },
                    style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant,
                )
                if (update.phase == Updates.Phase.AVAILABLE) Button(onClick = { onClose(); Updates.install(context) }) { Text("Update") }
            }
            Text("Version ${BuildConfig.VERSION_NAME}. Free software under the GPL; AirPlay support comes from the doubletake project.",
                Modifier.padding(top = 12.dp), style = MaterialTheme.typography.bodySmall, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
    }
}

@Composable
private fun Toggle(title: String, detail: String, on: Boolean, onChange: (Boolean) -> Unit) {
    Row(Modifier.fillMaxWidth().clickable(role = Role.Switch) { onChange(!on) }.heightIn(min = 64.dp).padding(vertical = 10.dp), verticalAlignment = Alignment.CenterVertically) {
        Column(Modifier.weight(1f).padding(end = 16.dp)) {
            Text(title)
            Text(detail, style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
        }
        Switch(on, onCheckedChange = null)
    }
}
