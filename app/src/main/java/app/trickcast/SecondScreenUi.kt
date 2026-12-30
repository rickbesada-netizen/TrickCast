@file:OptIn(ExperimentalMaterial3Api::class, ExperimentalComposeUiApi::class)

package app.trickcast

import android.graphics.Bitmap
import android.view.MotionEvent
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.ExperimentalComposeUiApi
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.input.pointer.RequestDisallowInterceptTouchEvent
import androidx.compose.ui.input.pointer.pointerInteropFilter
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.repeatOnLifecycle
import kotlinx.coroutines.delay
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlin.coroutines.resume

/** The phone's controls for a TV used as a second screen: a small live picture of it that works by touch. */
@Composable
fun SecondScreenControls(device: String, onClose: () -> Unit) {
    val context = LocalContext.current
    val screen by SecondScreen.current.collectAsStateWithLifecycle()
    val address by SecondScreen.address.collectAsStateWithLifecycle()
    var typed by remember(address) { mutableStateOf(address) }
    var text by remember { mutableStateOf("") }
    var picture by remember { mutableStateOf<ImageBitmap?>(null) }
    var width by remember { mutableIntStateOf(1) }
    val keepDrags = remember { RequestDisallowInterceptTouchEvent() }
    val lifecycle = LocalLifecycleOwner.current
    BackHandler(onBack = onClose)
    LaunchedEffect(screen) {
        val tv = screen ?: return@LaunchedEffect
        // Two pictures in turn: one on show, one being filled.
        val pictures = List(2) { Bitmap.createBitmap(960, 540, Bitmap.Config.ARGB_8888) }
        var next = 0
        lifecycle.repeatOnLifecycle(Lifecycle.State.STARTED) {
            while (true) {
                val into = pictures[next]
                val copied = suspendCancellableCoroutine { wait -> tv.copyTo(into) { if (wait.isActive) wait.resume(it) } }
                if (copied) { picture = into.asImageBitmap(); next = 1 - next }
                delay(120)
            }
        }
    }
    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text(device, fontWeight = FontWeight.SemiBold, maxLines = 1) },
                navigationIcon = { TextButton(onClick = onClose) { Text("Close") } },
                actions = { TextButton(onClick = { CastService.stop(context) }) { Text("Stop") } },
                colors = TopAppBarDefaults.topAppBarColors(containerColor = MaterialTheme.colorScheme.background),
            )
        },
    ) { padding ->
        Column(Modifier.fillMaxSize().padding(padding).imePadding().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(bottom = 24.dp)) {
            Box(
                Modifier.fillMaxWidth().aspectRatio(16f / 9f).clip(RoundedCornerShape(10.dp)).background(Color.Black)
                    .onSizeChanged { width = maxOf(1, it.width) }
                    .pointerInteropFilter(keepDrags) { event ->
                        if (event.actionMasked == MotionEvent.ACTION_DOWN) keepDrags(true) // or this page would scroll instead of the TV's
                        screen?.touch(event, width)
                        true
                    },
                contentAlignment = Alignment.Center,
            ) {
                picture?.let { Image(it, "What the TV shows. Touch it to use the page.", Modifier.fillMaxSize(), contentScale = ContentScale.FillBounds) }
                    ?: CircularProgressIndicator()
            }
            Text("Tap and scroll on the picture. You can leave TrickCast and use other apps; the TV carries on.",
                Modifier.padding(top = 10.dp), style = MaterialTheme.typography.bodyMedium, color = MaterialTheme.colorScheme.onSurfaceVariant)
            OutlinedTextField(typed, { typed = it }, Modifier.fillMaxWidth().padding(top = 16.dp), singleLine = true, label = { Text("Web address or search") },
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go),
                keyboardActions = KeyboardActions(onGo = { if (typed.isNotBlank()) screen?.open(typed) }))
            Row(Modifier.padding(top = 8.dp).horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Button(onClick = { screen?.open(typed) }, enabled = typed.isNotBlank()) { Text("Go") }
                FilledTonalButton(onClick = { screen?.back() }) { Text("Back") }
                FilledTonalButton(onClick = { screen?.open(SecondScreen.HOME) }) { Text("YouTube") }
            }
            OutlinedTextField(text, { text = it; screen?.type(it) }, Modifier.fillMaxWidth().padding(top = 20.dp), singleLine = true,
                label = { Text("Type on the TV") }, supportingText = { Text("Tap a box in the picture first.") },
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Send),
                keyboardActions = KeyboardActions(onSend = { screen?.enter(); text = "" }))
        }
    }
}
