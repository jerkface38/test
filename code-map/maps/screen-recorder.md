# Screen Recorder
about: Records a screen, one window or part of a screen, with computer sound and microphone, into one MP4. A small program in Go with its page shown in Windows' own web view. The same code also builds Phone and Screen Recorder. The reasons were written afterwards (12-24) by the same Claude chat that made the app, from the code's own comments and the notes kept along the way.

## problems
### P1 | Long recordings: your voice slowly slips behind the picture | high | shown by a test
The microphone and the PC each have their own clock, and they never agree exactly. The app never corrects for it. With a microphone that runs 0.01% fast (an assumed, ordinary amount) the voice is 0.36 s late after one hour and over a second late after three. With a microphone that runs slow, tiny gaps appear instead. How far off your own microphone is has not been measured. "Only record while I'm talking" hides it, because everything is lined up again each time you start talking.
fix: Measure how much sound is waiting, and stretch or squeeze it by a hair (under 0.1%, not hearable) so it stays level.
### P2 | One short hiccup leaves the sound late for the rest of the recording | high | shown by a test
When sound arrives late once (a very busy PC, a big game loading), silence is put in for the missing moment. Then the late sound comes in after it, and nothing ever takes the delay out again. One 0.6 s hiccup left the sound 0.5 s late until the end.
fix: Same repair as P1: when more is waiting than there should be, catch up.
### P3 | The wrong disk is being watched | high | shown by a test
"Low disk space" looks only at the drive your videos go to. While recording, the pieces for cuts, separate tracks and the last 30 seconds are written to drive C:, in the app's own folder. If your videos go to another drive, C: can fill up without a warning.
fix: Watch both drives and use the smaller number.
### P4 | The picture can freeze if the screen changes size while recording | high | from reading the code, needs Windows
When a full-screen game changes the resolution, the fast screen capture restarts but keeps its old size. Copying a picture into one of another size does nothing, so the video would keep showing the last picture, with no warning.
fix: Check the size after every restart and build the capture again when it changed.
### P5 | After a Windows permission box it stays in the slow way | medium | from reading the code, needs Windows
A permission box (the dark screen that asks yes or no), the lock screen or Ctrl+Alt+Del takes the screen away for a moment. The app moves to the slow capture and never goes back to the fast one, so the rest of the video can be choppy at 4K.
fix: Try the fast way again every few seconds.
### P6 | Windows may go to sleep in the middle of a recording | medium | from reading the code, needs Windows
Nothing tells Windows that a recording is going on. If nobody touches the mouse for as long as your sleep setting says, the PC can sleep and the recording stops there.
fix: Ask Windows to stay awake while recording. One line at the start, one at the end.
### P7 | Pieces of a crashed recording are kept but never mentioned | medium | shown by a test
After a crash the pieces stay in the app's own folder so nothing is lost. But the app never says so, and nothing ever cleans them up.
fix: At the next start, say "A recording wasn't finished. Put it back together?".
### P8 | Starting twice at the same moment makes two recordings | low | shown by a test
Two starts within the fraction of a second it takes to start are both accepted. The first one then runs with nothing able to stop it. The page blocks a double click, so this is unlikely in practice.
fix: Mark it as starting before the slow part, not after.
### P9 | An unplugged drive empties the list | low | shown by a test
If your videos are on a drive that is unplugged when the app looks, those recordings leave the list for good, with their chapter names. The videos themselves are fine.
fix: Hide them while the drive is away instead of removing them.
### P10 | Anything can close the app without its password | low | shown by a test
The "please close" message between two copies has no check on who sends it. Another program could close the app while it isn't recording, and so perhaps could a web page (a newer browser may block that). It can't do more than that.
fix: Refuse the message when it comes from a web page.
### P11 | An update in Claude Creations isn't noticed | low | shown by a test
The app looks for a version number in the file name. The file I put in Claude Creations is called just "Screen Recorder.exe", so the Update button never appears for it.
fix: Ask the file itself which version it is.
### P12 | One recording can be listed twice | low | shown by a test
If saving takes longer than 20 seconds after you close the window, the app and the page both finish the recording and both add it to the list. The video is fine.
fix: Let only the first one add it.
### P13 | The fast window capture can switch itself off until the next version | low | from reading the code
A note is left on disk during its first try so a crash there isn't repeated. If the app is closed or the PC loses power in that one second, it counts as a crash and the slow way is used until the next version.
fix: Allow a second try, and say it on screen.
### P14 | A private program could be missed after another one closes | low | from reading the code
Program names are remembered by Windows' process number while recording. Windows reuses those numbers. If a private program gets the number of one that just closed, its window isn't blacked out in that recording. Rare, but it's about privacy.
fix: Forget the numbers every few seconds.
### P15 | Phone app: one stuck piece from the phone holds up everything | medium | shown by a test
While a piece of the phone's video is arriving, everything else about the phone waits. If the phone leaves the Wi-Fi halfway through a piece, the status and Stop wait too.
fix: Receive the piece first, then take the lock only to write it.

## file: rec.go
group: engine
again: When a new kind of source is added, or when recordings come out of step or choppy.
### Shapes and rules of the engine
at: package main
does: Names the parts the recorder is made of: where pictures come from, where sound comes from, what writes the file. It also holds everything one recording remembers while it runs.
why: The engine only knows these shapes, not Windows itself. So the same engine runs on my test machine with pretend screens and sound, and every timing rule can be tested without a Windows PC.
others: Write it straight against Windows. Shorter, but then nothing could be tested before you run it.
breaks: Adding or renaming anything here means changing Windows' side and the pretend side together, or one of the two builds stops building.
proof: Every recording test uses it.
notice: The program doesn't build.
link: Pretend screens and sound | has to offer exactly the same parts as Windows does
### Remembering the first error
at: func (r *rec) setErr(
does: Keeps the first thing that went wrong and hands it to whoever asks.
why: Later errors are usually only a result of the first one.
others: Stop the program on an error: that would lose the recording. Keep all errors: noise.
breaks: If errors aren't kept here, a recording that failed looks like it's still going.
proof: The crash check (it used to be a suspect) gives the right message.
notice: Recording looks fine but the video stops early.
### Starting a recording
at: func startRec(
does: Opens the picture, the sound and the file, works out the video size, takes a first picture, then starts three workers at once: pictures, writing and sound.
why: Taking one picture and writing it before saying "recording" proves the whole chain works. Three workers means a slow moment in one doesn't hold up the others.
others: One worker that does everything in turn. Simpler, and it's what 1.0 did: at 4K it couldn't keep up.
breaks: The order matters. Sound has to be open before the clock starts, or the first second is out of step.
proof: TestRecPlain and TestRecVoiceFastRegion.
notice: Nothing happens when you press the red button, or an error appears under it.
link: Turn on: record what's chosen | nothing marks "starting" before this slow part runs (P8)
problem: P8
### Names of the working files
at: func (r *rec) tempName(
does: Makes the name of each piece, from the final video's name, in the app's own folder.
why: Pieces stay out of your videos folder, so you never see half files.
others: Next to the video: easier to find after a crash, but messy.
breaks: The cleanup looks for names that start with "replay". Change the names and the cleanup misses them.
proof: Every recording test checks that no working files are left.
notice: Files pile up in the app's own folder.
link: The working folder | cleans up by the start of the name
problem: P3
### Finishing a picture before it's written
at: func (r *rec) paint(
does: Blacks out private windows, moves the zoom, shrinks the picture to the video's size and puts your webcam on top. In that order.
why: Private windows go first so they can't show for even one picture. The webcam goes last so the zoom doesn't enlarge it.
others: Let the graphics card do it all. Faster at 4K, but far more code that can only be tested on Windows.
breaks: Change the order and either private windows leak or the webcam zooms along.
proof: TestZoom, TestPrivate and TestWebcam test the pieces. The order itself has no test.
notice: A private window shows for a moment, or the webcam jumps in size.
### Recording in pieces
at: // ---------- parts ----------
does: Opens a new file in the background when a cut or "last 30 seconds" needs one. The next picture goes there, without a gap. A piece is finished once both its picture and its sound are complete.
why: Opening a file takes Windows a moment. Doing it in the background means no missed pictures.
others: One file, and cut it afterwards: a cut could then only start at a key picture, up to a second off. With a new piece, the cut is exact.
breaks: A piece has to begin with a key picture. If sound and picture don't both report finished, the piece never closes and Stop waits.
proof: TestRecMessUp, TestRecReplay.
notice: A small jump where you pressed "I messed up".
problem: P3
### Writing pictures to the video
at: func (r *rec) encodeLoop(
does: Takes finished pictures one at a time and gives them to Windows' video encoder. Each is held until the next one arrives, so its exact length is known.
why: Pictures don't come evenly. Giving each its real length keeps the video in step with the sound.
others: Say every picture lasts 1/30 s: that was the bug in the early versions, where Windows repeated pictures to fill up.
breaks: If a picture's buffer isn't given back here, the recorder runs out of buffers and stops taking pictures.
proof: TestRecPlain compares a flash and a beep, picture by picture.
notice: The video plays too fast or too slow in places.
### Taking a picture, with a plan B
at: // grab takes a picture
does: Asks for the newest picture. If the fast way was taken away by Windows, it moves to the slower way and carries on. It also notices a minimized window.
why: Losing the fast way shouldn't end your recording.
others: Stop with an error. Or keep trying the fast way, which is what's missing now (P5).
breaks: Only one special error means "use plan B". Any other error ends the recording.
proof: The pretend capture can't lose the fast way, so this has no test. On your PC the slow way did run (1.6.0 log).
notice: The log says "switching to the slower capture".
problem: P5
### The picture clock
at: func (r *rec) videoLoop(
does: Decides when to take a picture. It checks twice per picture, follows the recording's own clock, handles switching sources, fast-forward and the jump when your voice starts a take.
why: Everything asks one clock, which stops when paused. If the PC is too slow, a picture is skipped and the one before simply lasts longer, so the time stays right.
others: Take a picture every 33 ms and count them: any delay then makes the video shorter than real life.
breaks: This is the heart. The pause clock, the voice gate, fast-forward and the pieces all meet here. A change here needs every recording test.
proof: TestRecPlain, TestRecVoiceFastRegion, TestLeadInIsNotSkipped.
notice: Choppy video, wrong length, or a jump when you begin to talk.
### Speed notes in the log
at: // logPerf writes
does: Writes every 10 seconds how long taking, shrinking and writing a picture took.
why: It's how we found that one window took 38 ms a picture at 4K, which led to the fast window capture.
others: Show it on screen: too much for daily use.
breaks: Nothing depends on it.
proof: Your own logs.
notice: No "perf" lines in the log.
### Switching to another screen or window
at: // doSwitch
does: Swaps the picture source while recording. The video keeps its size, so the new picture is fitted inside with black bars if needed.
why: An MP4 can't change its size halfway in a way every player understands.
others: Start a new piece in the new size and join them: many players would show it wrong.
breaks: The old source is closed only after the new one works. Turn that around and a failed switch ends the recording.
proof: native_e2e tests switching.
notice: After switching, an error or a wrong shape.
### Mixing the sound
at: // mixLoop mixes
does: Every 20 ms it takes sound from the computer and the microphone, cleans the microphone if asked, mixes them and writes them. It runs 100 ms behind the picture so late sound still fits.
why: Sound comes in uneven bits. Taking exactly as much as the clock says keeps the total length right.
others: Write sound as it arrives: simpler, but it drifts away from the picture by itself. Best would be this way plus a tiny speed correction, which is missing (P1).
breaks: It must never pass the newest picture, because a new piece may begin there. The 100 ms has to stay longer than Windows' usual delay.
proof: Flash and beep tests over a few seconds. Long recordings were not tested until now, and that test fails.
notice: Lips and voice don't match late in a long video.
problem: P1, P2
### Pause and "Record anyway"
at: func (r *rec) closeSound(
does: Closes the sound devices, and passes Pause and "Record anyway" on to the voice gate.
why: The gate is the one place that decides if we're recording.
others: Let the page stop the clock itself: two places could then disagree.
breaks: Bypass the gate and sound and picture start at different moments.
proof: TestPauseButtonAndForce.
notice: Pause doesn't pause.
### I messed up
at: // ---------- "I messed up" ----------
does: Finds where your last take began, marks everything from there as cut, and opens a new piece to carry on in. Pressed again before you say anything new, it goes back one more take.
why: The microphone already tells where you started talking, so you don't have to look for the place.
others: Always cut the last 10 seconds: that's the plan B when there's no microphone.
breaks: Leans on the voice detector. If that gets worse, cuts start in the wrong place.
proof: TestRecMessUp presses it three times and takes one back. Used on your PC on 12-22.
notice: Too much or too little is gone after pressing it.
### Chapter marks
at: // Mark 
does: Remembers a moment when you press Mark, and works out where it ends up after cuts. Two presses in a row count once.
why: Marks are kept as picture numbers, which don't move when time is cut elsewhere.
others: Write them inside the MP4: some players show those, YouTube doesn't read them.
breaks: The trimming code uses the same sum. Change it and chapters move after a trim.
proof: TestMarks, TestRecMarks.
notice: A chapter begins a little early or late.
### Taking a cut back
at: // PutBack
does: Undoes the last "I messed up", and works out how much time is cut in all.
why: Nothing is thrown away until you stop, so undo is only forgetting the cut.
others: Really delete at once: saves disk, but no way back.
breaks: The time on screen is the clock minus this sum.
proof: TestRecMessUp.
notice: The time shown jumps to a strange number.
### The last 30 seconds
at: // ---------- the last seconds ----------
does: Keeps recording in pieces of 45 seconds, throws old pieces away, and joins the newest ones when you press Save.
why: Your graphics card does the encoding, so this costs little memory.
others: Keep it in memory: no disk wear, but 30 s of 4K needs room and a second way to write files.
breaks: Pieces must be longer than 30 s or a save could come up short.
proof: TestRecReplay.
notice: The saved clip is shorter than 30 seconds.
problem: P3
### Stopping
at: // ---------- the end ----------
does: Stops the three workers in order, closes everything, waits until all pieces are finished, then makes the final video. Works only once, however often it's called.
why: Pictures first, then writing, then sound: that way the sound ends with the last picture.
others: Stop everything at once: the end would be cut off now and then.
breaks: Another order can leave it waiting forever. There's no time limit on the waiting.
proof: Every recording test. I also suspected it would crash when the encoder fails at once. I tested that: it doesn't.
notice: "Saving…" stays on screen.
### Making the final video
at: // finishFile leaves
does: A simple recording stays as it is. With cuts, separate tracks or wrong picture times, the pieces are joined into a new file, and only when that's complete are the pieces removed.
why: Never remove anything until its replacement exists.
others: Always join: safer for old players, but slower and needs room for a second copy.
breaks: Changing how pieces are named or timed shows up here first.
proof: TestRecMessUp, TestRecEverythingCut. Not covered: what happens when the final rename fails (the finished file then stays as ".new" and the message doesn't say so).
notice: "The pieces couldn't be joined".
### What the page sees
at: func (r *rec) Status(
does: Gathers time, size, sound levels and warnings into one answer.
why: One picture of everything at one moment, so numbers on screen belong together.
others: Send each change by itself: more traffic and more ways to get out of step.
breaks: The page reads these by name. Rename one here and that part of the page goes blank, without an error.
proof: native_e2e.
notice: A meter or warning on the page stops working.

## file: native.go
group: sound
again: When sound is out of step, too soft or crackles.
### Names shared by the page and the engine
at: package main
does: The lists of settings a recording gets and the state it reports back.
why: Each field also has the name the page uses, in one place.
others: Separate lists for page and engine: more typing, more mistakes.
breaks: The page finds these by name. A renamed one goes quiet instead of giving an error.
proof: native_e2e.
notice: A setting has no effect.
### How big the video gets
at: // bitrateFor matches
does: Picks the number of bits per second from the picture size, pictures per second and Small, Standard or High.
why: Screens are mostly still, so this is far lower than for film. Your early files were too big.
others: Constant quality: better, but Windows' encoders don't all offer it.
breaks: The page has the same sum to show "MB a minute". Change one, change both.
proof: TestBitrateMatchesPage compares the two.
notice: Blurry text, or huge files.
link: Page: file size and time sums | the same sum is written there again
### The clock that stops when paused
at: // ---------- a clock that stops while paused ----------
does: Counts recorded time only. It can jump back a little so the start of your first word is kept, and can be moved forward for fast-forward.
why: Picture, sound, chapters and cuts all use this one clock.
others: Count pictures: wrong as soon as one is skipped.
breaks: Everything. This is the most depended-on idea in the app.
proof: TestPauseClock.
notice: Wrong length, or sound and picture apart after a pause.
### Sound from one device
at: // ---------- audio ----------
does: Takes sound in whatever form a device gives it, turns it into one standard form (48,000 a second, stereo), boosts it and keeps it waiting for the mixer.
why: Microphones differ a lot. After this step the rest never has to care.
others: Let Windows convert everything. It's asked to, but some devices refuse, so this stays as plan B.
breaks: The waiting line is where lateness hides: it can grow to 2 seconds before anything is thrown away.
proof: TestAudioInFormats, TestSetFormat. The new long test fails (P1).
notice: Voice too late, crackling, or silence.
problem: P1, P2
### Mixing to the final sound
at: // mixTo16 adds
does: Adds the sources together and rounds off peaks softly.
why: Two loud sources together go over the limit. Cutting them off hard crackles.
others: Make everything softer beforehand: then your voice is too quiet, which was already your problem.
breaks: The separate tracks use it too.
proof: TestMix.
notice: Crackling at loud moments.

## file: voice.go
group: sound
again: When it starts without you talking, or misses your first word.
### Is this a voice?
at: package main
does: 50 times a second it checks if the sound hums like a voice: a pattern that repeats 70 to 400 times a second and is clearly louder than the background.
why: Loudness alone would start on typing, clicks and fans. A hum is what those don't have.
others: A small AI voice detector (such as Silero): better in noise and with singing, but adds a large extra file. Windows has none built in.
breaks: "I messed up", "Only record while I'm talking" and fast-forward all lean on it.
proof: TestRealVoice, TestNoiseDoesNotRecord. Whispering and music were not tested.
notice: Recording starts by itself, or doesn't start when you talk.
### Holding sound back until needed
at: // ---------- audioIn: holding back sound while closed ----------
does: While waiting it keeps only the last 0.8 seconds. When recording begins, that goes in front so your first word is whole, and the waiting line is set to exactly the right length.
why: By the time a voice is noticed, the word has already begun.
others: Start late and lose the first syllable, as most apps do.
breaks: Because it resets the waiting line, P1 and P2 don't show in this mode.
proof: TestLeadInAndSync.
notice: The first word is cut off.
### Open or closed: the gate
at: // ---------- the gate ----------
does: The one place that decides if we're recording: your voice, the Pause button or "Record anyway". It opens and closes picture and sound at the same instant.
why: If each decided for itself they'd be a fraction apart, and that adds up with every pause.
others: Pause picture and sound separately: that is how they drift apart.
breaks: Anything that pauses or starts goes through here.
proof: TestPauseButtonAndForce, TestLeadInAndSync.
notice: Sound and picture apart after many pauses.
### Fast-forward for the quiet parts
at: // ---------- fast-forward: the time without talking, sped up ----------
does: While you're not talking it takes a picture only now and then, and only if the screen really changed. A blinking cursor or the clock doesn't count.
why: Five quiet minutes become seconds, and a still screen adds nothing.
others: Speed it up afterwards in an editor: that needs re-encoding everything.
breaks: The small-change limit decides what counts. Too low and the taskbar clock adds pictures, too high and small typing goes missing.
proof: TestFastForward, TestFastIgnoresSpecks.
notice: Quiet parts are too long, or something you did is missing.
### Where a take began
at: // voiceState says
does: Keeps the moments you began to talk and gives the last one to "I messed up".
why: Asked again before you say anything new, it goes one further back.
others: Ask you to point at the place: slower than just saying it again.
breaks: Used only by "I messed up" and taking it back.
proof: TestRecMessUp.
notice: "I messed up" cuts from the wrong place.

## file: denoise.go
group: sound
proof: TestDenoise measures the noise and the voice before and after. Not judged by ear on your microphone.
### Taking out a steady hum or hiss
at: package main
does: Learns the background noise from the quietest moments and turns those pitches down. Works in small overlapping steps, which adds 0.02 s.
why: Light, no extra files, and it can't change words. It can only make them softer.
others: An AI cleaner (RNNoise, DeepFilterNet): much better with barking or typing, but heavier and sometimes eats words. A good one to compare if this isn't enough.
breaks: Only the microphone goes through it, before the mixing.
notice: Your voice sounds hollow or like under water.
again: When you tried it and don't like how it sounds.
### The maths under it
at: func fft(
does: Splits sound into its pitches and puts it back together.
why: A short well-known method, so no outside library was needed.
others: A library: faster, but this takes almost nothing already.
breaks: Only the noise reduction uses it.
notice: Loud garbage in the sound when noise reduction is on.
again: Never, unless something else needs it.

## file: nv12.go
group: picture
again: When colours look wrong or 4K isn't smooth.
### Fitting a picture in the video
at: package main
does: Works out the video's size and where the picture goes in it, always in even numbers, at most 4096 by 2304.
why: Video encoders refuse odd sizes, and many refuse larger ones.
others: Stretch to fill: people get wide faces.
breaks: The webcam and the zoom count on the same place.
proof: TestScaleAndLetterbox, TestOutSize.
notice: Black bars, or a stretched picture.
### Turning the screen into video colours
at: type nv12Conv struct
does: Changes each picture to the form video encoders take, on all processor cores, and shrinks it on the way.
why: Windows' own way was too slow at 4K and repeated pictures to keep up. This was the big fix of 1.3.0.
others: The graphics card itself: likely much faster again, and the first thing to try if 4K at 60 must be smooth. More Windows-only code.
breaks: The colour numbers have to match what the video file says about itself, or everything looks washed out.
proof: TestNV12Colours, TestNV12RoundTrip, TestConvertSpeed. About 12 ms a picture on your PC.
notice: Washed-out or greenish colours, choppy 4K.
link: Making the video file | the file is labelled with the colour rules used here
### The mouse pointer
at: // ---------- the mouse pointer drawn into a picture ----------
does: Draws the pointer into the picture. The fast screen capture gives the pointer separately.
why: Only the lines it touches are copied, so it costs nothing.
others: Leave it out: useless for showing how something works.
breaks: Writing on the original instead of a copy leaves a trail of pointers.
proof: TestCursor.
notice: No pointer, or a trail.

## file: picture.go
group: picture
again: When you want the effect to look different.
### Zooming in on your click
at: package main
does: Glides in when you click, follows the mouse when it nears the edge, and goes back after 3 seconds without clicking or typing.
why: It moves like a spring that never overshoots, so it's calm to watch.
others: Zoom afterwards, as Screen Studio does: you can change your mind later, but it needs an editor and re-encoding.
breaks: Uses the pointer's place on the desktop. With a second screen that place must be corrected first.
proof: TestZoom.
notice: It zooms to the wrong spot or won't go back.
### Part of a screen
at: // ---------- part of a screen ----------
does: Records the whole screen and passes on only the box you drew.
why: Works with every way of capturing, at no cost: nothing is copied.
others: Ask Windows for only that part: not possible with the fast way.
breaks: The box is stored as numbers on that screen. After changing the resolution it's in another place.
proof: TestRecVoiceFastRegion.
notice: The wrong part is recorded.
link: Page: part of a screen | writes the box as "region:screen:x:y:w:h", read here
### Private windows
at: // ---------- private windows ----------
does: Works out which parts of a private window you can really see and paints those black.
why: Painting the whole window would also black out what lies on top of it.
others: Ask Windows to leave the window out: only a program itself can ask that for its own windows.
breaks: This is privacy. A mistake here shows something you wanted hidden.
proof: TestPrivate for the shapes. Real windows on your PC: not tested.
notice: You see a private window in a video.
problem: P14
### Your webcam in a corner
at: // ---------- webcam ----------
does: Puts the newest webcam picture on the video, round or as a rectangle. If the webcam stops for 2 seconds, it disappears.
why: Drawn into the finished picture, so it stays sharp and doesn't zoom along.
others: Record it as its own video: more freedom later, twice the files. The phone app does it that way.
breaks: Shared with the phone app, which uses the bigger sizes.
proof: TestWebcam.
notice: No webcam, or a frozen one. On a very narrow recording a rectangle that doesn't fit is left out without saying so.

## file: mp4join.go
group: file
again: When a video won't open somewhere, or an editor complains.
### Reading a video file
at: package main
does: Reads where every picture and every bit of sound is in an MP4. Handles what Windows writes, ordinary files, and files cut short by a crash.
why: Knowing exactly where everything is means nothing has to be re-encoded.
others: ffmpeg: does all of this and more, but adds about 100 MB to a small app.
breaks: Joining, trimming, the list's lengths and the final check all begin here.
proof: TestRealWindowsFile with your own recording from 12-20.
notice: "Damaged file" on a video that plays fine.
### Finding the right track
at: func pickTrack(
does: Finds the picture, or the first, second or third sound track, and gives the video's length.
why: The length comes from what's really in the file, not from what its label says, because that was wrong before.
others: Trust the label: that's how the list showed wrong lengths.
breaks: An empty track is skipped, so track numbers can shift.
proof: TestJoinParts.
notice: Wrong length in the list.
### Joining pieces and leaving out cuts
at: // ---------- joining ----------
does: Puts pieces together without the cut parts, gives each picture its true moment, picks for each moment the sound that belongs there, and writes one file.
why: No quality is lost and it takes seconds. Sound is looked up by time, so any number of cuts can't push it out of step.
others: Re-encode: exact to the picture anywhere, but slow and slightly worse each time.
breaks: "I messed up", separate tracks, last 30 seconds and Trim all end here. A mistake here hits every edited video.
proof: TestJoinParts, TestRecMessUp, TestTrim: checked by playing the result and comparing flash and beep.
notice: A cut that jumps, sound that doesn't match after a cut.
### Building the file's index
at: type chunk struct
does: Writes the part of an MP4 that tells a player where everything is, including the names of the sound tracks.
why: Room for files over 4 GB is built in from the start.
others: Let Windows write it: it can't join without re-encoding.
breaks: One wrong number and no player opens the file.
proof: Every joined test file is played by ffmpeg without a complaint. DaVinci Resolve and Premiere were not tried.
notice: "Can't play this file".

## file: mp4fix.go
group: file
again: Could go when the old "Browser" way of recording goes.
### Writing the length into a file
at: package main
does: Chrome's recorder and phones write files without a length. This puts it in. If a file isn't exactly as expected, it's left alone.
why: Without it some players show no length and can't skip ahead.
others: Join the file again with the newer code: that would replace this whole file. A good candidate for less code.
breaks: The phone app needs it. Screen Recorder needs it only for the old "Browser" way. For its own files it does nothing except write "length fix skipped" in the log.
proof: TestFixDurations.
notice: A phone video without a length.
### Splitting a file into its boxes
at: type box struct
does: An MP4 is a row of labelled boxes. This finds them, then fills in the length for MP4.
why: It checks each size first, so a damaged file gives an error and not a crash.
others: The newer reader could do it all.
breaks: The joining code uses the box finder too.
proof: TestFixDurations.
notice: "Bad box size" in the log.
### The same for WebM
at: // ---------- WebM ----------
does: The same job for WebM files, which work in another way.
why: Only for the old "Browser" way and some phones.
others: Drop WebM altogether.
breaks: Nothing else.
proof: TestFixDurations.
notice: A WebM without a length.
### The real length
at: // ---------- the real length, from the file's own timestamps ----------
does: Finds how long a video really is from what's inside it.
why: The time counted while recording can be a little off.
others: Believe the counted time.
breaks: The list uses it.
proof: TestFixDurations.
notice: Wrong length in the list.

## file: trim.go
group: file
again: When you want cuts exact to the picture, or want to trim other videos.
### Where a video can be cut
at: package main
does: Reads a recording and lists the places a piece can start: one about every second.
why: A video can only start at a key picture. This is why the handles move in steps.
others: Re-encode only the second around the cut (called smart cut): exact and still fast. That's the best upgrade if the steps bother you.
breaks: The page draws the handles from this list.
proof: TestTrim, TestTrimRealWindowsFile.
notice: "This file can't be trimmed here".
### Saving the trimmed copy
at: func trimName(
does: Makes a new file next to the original, called "(trimmed)", and never touches the original.
why: You can always go back.
others: Overwrite: saves disk, no way back.
breaks: Uses the joining code for the real work.
proof: TestTrim, trim_e2e.
notice: No new file, or a message in the trim window.
### Trim: what the page can ask
at: func (a *App) trimRoutes(
does: Plays a recording in the trim window, tells where cuts can go, and does the trim. Only for files in the list, and not while recording. Moves the chapters along.
why: "Only files in the list" means the page can't be used to read other files on your PC.
others: Allow any file: handy, but less safe.
breaks: If the list loses a recording (P9), it can't be trimmed any more either.
proof: trim_e2e.
notice: "Not a recording in the list".

## file: server.go
group: server
again: When the page needs something new from the program.
### Version and the page files
at: package main
does: Holds the version number and packs the page inside the program.
why: One .exe with nothing beside it to lose.
others: Loose files next to it: easier to change, easier to break.
breaks: The page's "What's new" has to start with the same version by hand.
proof: update tests.
notice: Wrong version at the bottom of the window.
### Settings and the list of recordings
at: // ---------- settings ----------
does: The settings, their standard values, and the last 8 recordings with chapters. All in one small file in the app's own folder.
why: One readable file. Every value is checked when it's loaded, so a damaged file can't stop the app.
others: The Windows registry: harder to see and copy. A database: far too much for this.
breaks: The page reads each setting by its written name. Webcam place, size and shape are the only ones not checked.
proof: native_e2e saves and loads them.
notice: A setting is forgotten or jumps back.
### What the program needs from Windows
at: type App struct
does: What the running app remembers, and the list of things only Windows can do: pick a folder, open a file, minimize, disk space.
why: Same idea as the engine: a pretend Windows lets the page be tested.
others: Call Windows directly from everywhere.
breaks: Adding something here means adding it to the pretend Windows too.
proof: All page tests run on it.
notice: The program doesn't build.
link: The pretend Windows | must offer the same list
### Loading and checking settings
at: func (a *App) settingsPath(
does: Loads and saves the settings, repairs odd values, and knows where recordings go: your folder or Windows' own Screen Recordings folder.
why: A new version may bring settings an old file doesn't have.
others: Give up on a bad file: you'd lose your settings.
breaks: The checks for pictures per second and file type are written twice, here and where the page saves.
proof: native_e2e.
notice: Recordings go to another folder than you chose.
### One copy at a time, and handing over
at: // ---------- server ----------
does: Takes a fixed door number on your own PC. If another copy is there, the newer one asks the older to close, otherwise it only brings it to the front.
why: Two copies would both record and both want the shortcuts. It also makes updating work.
others: A named lock in Windows: safer for "only one", but it can't pass on a message.
breaks: The first words of the answer must stay the same, or an old version can't recognise a new one.
proof: update_e2e, TestVersionLess.
notice: Nothing seems to happen when you open the app.
problem: P10
### Answers to the page
at: func writeJSON(
does: Sends answers and errors, and gives the page the whole state at once. Recordings that aren't on the disk any more are left out.
why: The page redraws from one full picture, so it can't show half old and half new.
others: Send only what changed.
breaks: The list is changed while it's only being read. That's what causes P9.
proof: native_e2e.
notice: A recording is gone from the list.
problem: P9
### The door: who may ask what
at: func (a *App) handler(
does: Gives out the page, answers other copies of itself, and checks a secret for everything the page asks. The secret is new every time you start.
why: Only this window should be able to start a recording or read your screen.
others: No server at all, and talk through the web view: safer still, but then the page couldn't be tested in a normal browser.
breaks: Take the secret check away and any website could take pictures of your screen.
proof: native_e2e asks without the secret and is refused.
notice: "Bad token".
problem: P10
### State, settings and folder
at: api("state"
does: Gives the page everything it shows, saves changed settings, and opens Windows' folder picker.
why: The page sends all settings each time, but never the list: only the program changes that.
others: Save one setting at a time.
breaks: If the page sent the list too, it could overwrite a recording that was just added.
proof: native_e2e.
notice: A setting jumps back.
### Starting a file for the old Browser way
at: api("start"
does: Makes the file for a recording made by the browser engine.
why: Kept as plan B for a PC where the normal way won't start.
others: Remove the old way: about 300 lines less to look after. Worth thinking about, since you never use it.
breaks: Three other pieces belong to this old way: receiving, finishing and the length fix.
proof: rec_test.py.
notice: "Try the old way" doesn't work.
### Screens, windows, small pictures and microphones
at: api("sources"
does: Lists what can be recorded, with small pictures, and which microphones there are.
why: You pick from pictures instead of Windows' own box.
others: Windows' own picker: always complete, but it asks every time.
breaks: The page asks every 5 seconds, so it has to stay fast.
proof: native_e2e.
notice: Empty list or grey squares.
### Turn on: record what's chosen
at: api("native/start"
does: Makes the file, stops the "last 30 seconds", and starts the real recording.
why: Only one thing records at a time.
others: Let both run: twice the work for your graphics card.
breaks: The phone app puts its file somewhere else at exactly this point.
proof: native_e2e. The new two-at-once test fails.
notice: "Already recording" when it isn't.
problem: P8
### While recording: force, switch, status, pause, stop
at: api("native/force"
does: Passes your buttons on to the running recording and gives its state.
why: Thin on purpose: all decisions are made in the engine.
others: Decide here: then there'd be two places to look.
breaks: Status is asked four times a second.
proof: native_e2e.
notice: A button does nothing.
### Receiving the old Browser way
at: api("chunk"
does: Writes the pieces the browser engine sends, in order, then finishes the file and adds it to the list.
why: Written as it comes, so a crash keeps what was there.
others: Collect it all in memory first.
breaks: Adding to the list is written here a second time. A change to the list must be made in both places.
proof: rec_test.py.
notice: "Chunk arrived, expected".
link: The working folder | "addRecent" does the same thing and could replace this
### Open, forget, window and title
at: api("open"
does: Plays a recording or shows it in its folder, takes one off the list, and minimizes or titles the window. It also feeds the small floating control.
why: Only files in the list can be opened.
others: Open any path the page gives: less safe.
breaks: The floating control only knows what's sent here.
proof: native_e2e.
notice: The floating control shows the wrong time.
### Updating
at: api("update/check"
does: Looks for a newer version, checks it, swaps it in, and starts it.
why: No download page needed. The old program is kept until the new one runs.
others: An installer, or updating from GitHub by itself: easier for others, but then the app goes online.
breaks: If a later step fails, the old one has to be put back.
proof: update_e2e.
notice: "Couldn't update".
problem: P11
### Finding a free file name
at: // newFileLocked
does: Makes a file named after the date and time, and adds (2) if it exists.
why: It never writes over something.
others: Ask for a name each time: slows you down.
breaks: The names look like Snipping Tool's on purpose.
proof: native_e2e.
notice: "Couldn't find a free file name".
### Finishing a recording
at: // stopNative finishes
does: Stops the engine, measures the real length, moves the chapters and adds it to the list.
why: Something that went wrong halfway still leaves you what was recorded.
others: Throw away a recording that had an error.
breaks: The page and the closing window can both come here.
proof: native_e2e. The new listed-twice test fails.
notice: Saved, but not in the list, or in it twice.
problem: P12
### Closing, starting up and the disk check
at: // closeAll closes
does: Finishes a running recording when the app closes, sets everything up at the start, and adds the free disk space to the status.
why: Closing the window must never lose a recording. I suspected a long save could be cut off after 20 seconds. I read it through: the app waits, so it's fine.
others: Ask "are you sure?" when closing.
breaks: The disk check looks at one drive only.
proof: list_e2e. The new two-disks test fails.
notice: Recording stops because a disk is full.
problem: P3

## file: extras.go
group: server
again: When you add another extra.
### The working folder
at: package main
does: The folder for pieces, the choice of settings for a recording, the last 30 seconds on and off, and adding a recording to the list.
why: Pieces of a crashed recording are left alone on purpose, so nothing is lost.
others: Clean everything at the start: tidy, but it could remove your only copy.
breaks: The last 30 seconds starts again when a setting that matters changes. A new setting has to be added to that check.
proof: native_e2e, TestRecReplay.
notice: "Save the last 30 seconds" gives an old picture or sound setting.
problem: P3, P7
### Webcam, marks, messed up and last 30 seconds
at: func (a *App) extraRoutes(
does: Receives webcam pictures from the page and passes the extra buttons on.
why: The page can open a webcam easily. In Windows code that's a lot of work.
others: Open the webcam in the program: a little less delay.
breaks: A webcam picture must be exactly the size it says.
proof: native_e2e.
notice: No webcam in the video.

## file: list.go
group: server
again: When you want more from the list, such as deleting or searching.
### Safe file names and enough room
at: package main
does: Turns what you type into a name Windows accepts, and decides when there's too little room to finish a video.
why: Windows refuses names like CON and signs like ? and :. Finishing with cuts needs room for a second copy for a moment.
others: Show Windows' own error.
breaks: The 500 MB spare is also written in the page's own sum.
proof: TestCleanName, TestNoRoom.
notice: A name comes out shorter than you typed.
link: Page: room on the disk | uses the same 500 MB
### Rename, chapters and pictures
at: func (a *App) listRoutes(
does: Renames a recording on disk and in the list together, saves chapter names, and saves a picture out of a video.
why: The old name stays in the list if the disk refuses.
others: Rename only in the list: confusing.
breaks: Everything finds a recording by its full path, so rename has to change it everywhere at once.
proof: list_e2e.
notice: "It couldn't be renamed".

## file: update.go
group: server
again: If others start using it: it should then check a signature.
### Finding a newer version
at: package main
does: Looks next to itself, in Downloads, on the Desktop and in Claude Creations for a file with a higher version number in its name.
why: No internet needed.
others: Ask GitHub: always current, but the app would go online.
breaks: The name must hold a number. The plain name in Claude Creations doesn't.
proof: TestFindAndStage. The new plain-name test fails.
notice: No Update button although there's a new one.
problem: P11
### Checking and swapping the program
at: func copyFile(
does: Copies the new program aside, asks it for its version, and only then swaps. A running program can be renamed but not overwritten, so the old one steps aside.
why: A half download can't replace a working program.
others: Trust the file name.
breaks: The question "which version are you" has to keep working in every future version.
proof: TestFindAndStage, TestInstallOver, update_e2e.
notice: "Says it is another version".

## file: main_windows.go
group: windows
proof: Used on your PC (1.6.0 and before). It can't be tested here.
again: When Windows changes something, or the window looks wrong.
### Window basics
at: //go:build windows
does: Finds your Videos folder, minimizes, brings to front, sets the title and opens files.
why: Windows wants window work done on the window's own thread, so it's handed over there.
others: A larger window library: more than this needs.
breaks: Waiting for the window's thread from that same thread hangs the app.
notice: The window doesn't come back after recording.
### Windows' folder picker
at: // ---------- the folder picker
does: Opens the normal "choose a folder" window.
why: The page can't choose a real folder by itself.
others: Type the path by hand.
breaks: Its small helper for calling Windows is used by all the capture and sound code.
notice: "Change folder" does nothing.
### Shortcuts that work everywhere
at: // ---------- the hotkey ----------
does: Asks Windows for Ctrl+Alt+R, X, S and M. If another program has one, it takes a spare letter and the page shows that.
why: You need Stop when the app is hidden.
others: Listen to all keys: works always, but looks like spying to a virus scanner and a game's anti-cheat.
breaks: Each shortcut calls the page by name.
proof: TestTakenShortcut is written but can only run on Windows.
notice: A shortcut does nothing.
link: Page: shortcuts and closing | called by name as onHotkey and onPill
### Starting the program
at: func messageBox(
does: Opens the log, makes sure there's one copy, starts the server and the window, and colours the title bar. Closing during a recording saves first.
why: If the page can't answer within 20 seconds, the program finishes the recording itself.
others: Refuse to close while recording.
breaks: The order matters: the floating control has to exist before the page can use it.
notice: The app doesn't open. The log says how far it came.
problem: P6, P12

## file: pill_windows.go
group: windows
proof: Used on your PC (1.6.0 and before). It can't be tested here.
again: If you want more buttons on the floating control.
### The floating control
at: //go:build windows
does: The small see-through bar with the time, Pause, Stop and "I messed up". Windows keeps it out of the video. If Windows can't, it isn't shown at all.
why: Drawn by hand, so it needs almost no memory and never takes the keyboard from your game.
others: A second web window: prettier, but about 50 MB and it can steal the focus.
breaks: The places of the buttons are written twice, once for clicking and once for drawing.
notice: Pressing Stop does Pause, or the bar shows up in a video.
### Hiding the "sharing" bar, and where updates are looked for
at: // ---------- hiding the browser engine's
does: Only for the old Browser way: hides Windows' "is sharing your screen" bar. Also lists the folders where updates are looked for, and finds which windows belong to the app's own web view.
why: The bar was in your first video.
others: Goes away together with the old Browser way.
breaks: The list of open windows also uses the part that finds the app's own web view.
notice: The sharing bar shows up in the old way.

## file: native_windows.go
group: windows
proof: Used on your PC (1.6.0 and before). It can't be tested here, only built.
again: After a big Windows update, or with a new graphics card or microphone.
### Windows' own numbers
at: //go:build windows
does: The exact codes Windows uses for video, sound and windows, checked against its official headers.
why: Written out here so no extra library is needed.
others: A library that wraps them: large and partly out of date.
breaks: One wrong digit crashes the app without a message.
notice: The app vanishes at the start of a recording.
### Pictures the old way, and the pointer
at: // ---------- GDI capture ----------
does: Copies the screen with Windows' oldest method, and draws the mouse pointer on it.
why: Works on every PC, so it's the plan B. It's also used for the small pictures you pick from.
others: The fast way for everything: some PCs refuse it.
breaks: Every picture memory made here must be given back, or Windows runs out.
notice: Black small pictures.
### What can be recorded
at: // ---------- sources ----------
does: Lists screens and open windows like Alt+Tab does, and leaves out hidden helpers and overlays.
why: The rules were tuned to your PC: Razer's overlay showed up at first.
others: Ask Windows' own picker.
breaks: A window is known by a number that changes when it's reopened, so your choice can't be remembered after closing it.
notice: A window is missing from the list.
### Small pictures of windows
at: var thumbSem
does: Makes the small pictures, at most three at a time. A minimized window shows its icon.
why: A window has to draw itself for this, which takes a moment.
others: Windows' own live previews: smoother, but they can't be placed inside a web page.
breaks: A window that hangs could hold up one of the three places. Seen in the code, not proven.
notice: Small pictures stop loading.
### Listing microphones
at: // ---------- microphones ----------
does: Gets all microphones by name, and which one Windows uses.
why: Names from Windows itself, without asking for permission.
others: Let the page list them: only after a permission question.
breaks: The microphone's own code is stored in your settings. A new USB port can give it a new one.
notice: Your microphone isn't in the list.
### Recording sound, and finding it again
at: // ---------- WASAPI capture ----------
does: Records what plays on your PC and your microphone. If a device goes away or you change speakers, it opens the right one and carries on.
why: Before 1.8.0 the sound was gone for the rest of the recording. That cost you half an hour of sound on 12-22.
others: Record one program's sound only: possible in newer Windows and a good later feature, for example the game without Discord.
breaks: Looking for a device takes a moment. That's one of the hiccups in P2.
proof: The part that comes back after a change is new in 1.8.0 and hasn't run on your PC yet, as far as I know.
notice: "Looking for it again" stays on screen.
problem: P2
### Making the video file
at: // ---------- the Sink Writer ----------
does: Gives pictures and sound to Windows, which makes the MP4 with your graphics card's encoder.
why: Comes with Windows, uses your 5070 Ti, and writes as it goes, so a crash keeps what was there.
others: ffmpeg or OBS' own parts: more formats such as AV1, much bigger app. AV1 through Windows is worth comparing for smaller files.
breaks: The colour labels here have to match the colour sums. The order of these calls is fixed by Windows.
notice: "Windows' video encoder didn't start".
### Joining Windows to the engine
at: // ---------- what rec.go needs from Windows ----------
does: Picks the right capture for what you chose, finds the sound device, and tries five ways to start the encoder, best first.
why: If the graphics card says no, a slower way still records.
others: One fixed way, and an error on other PCs.
breaks: The engine uses these by shape. The pretend side has to change along.
notice: The log shows which way was picked.
### Clicks, typing and private windows
at: nGetAsyncKeyState = user32
does: Tells the zoom where you click and whether you type (never which keys), and tells which private windows are visible.
why: "Something was pressed" is enough. Reading real keys would be wrong for this and could upset an anti-cheat.
others: A keyboard hook.
breaks: Clicks on the floating control are left out on purpose.
notice: Zoom doesn't react, or a private window shows.
problem: P14

## file: capture_windows.go
group: windows
proof: Used on your PC (1.6.0 and before). It can't be tested here, only built.
again: If a video freezes, goes black, or a game isn't in it.
### Tools for fast capture
at: //go:build windows
does: The codes for talking to the graphics card, and a helper that cuts a picture into rows.
why: Checked against the official headers.
others: A library.
breaks: One wrong number crashes the app.
notice: The app vanishes at the start of a recording.
### The slow way: a screen
at: // ---------- GDI: a screen ----------
does: Copies a whole screen the old way.
why: Plan B that works everywhere.
others: None that works on every PC.
breaks: Some full-screen games are black this way.
notice: Choppy at 4K.
### The slow way: one window
at: // ---------- GDI: one window ----------
does: Asks a window to draw itself again for each picture, also when it's covered.
why: The only old way that works for a covered window.
others: The new fast window capture, which goes first now.
breaks: A program that doesn't answer holds up the recording.
notice: About 20 pictures a second at 4K.
### The fast way: a screen
at: // ---------- DXGI Desktop Duplication: a screen ----------
does: The graphics card hands over the finished picture of your screen.
why: At 4K it's fast enough for 60 a second, and full-screen games are in it.
others: Windows' newer capture (used for windows here): also gives the pointer and survives size changes better. Worth comparing for screens too, because it could solve P4 and P5.
breaks: Windows takes it away at a permission box, the lock screen, or when a game changes the screen.
notice: The log says "access lost". The picture stands still.
problem: P4, P5
### The pointer, and which way is used
at: // ---------- the mouse pointer as a picture
does: Works out what the pointer looks like by drawing it on black and on white, and chooses the fast way or the slow way for a screen.
why: Windows gives the pointer separately, and some pointers have see-through parts.
others: Always draw a normal arrow: wrong over text and in games.
breaks: The see-through sum is shared with the test.
notice: A black box around the pointer.

## file: capture_wgc_windows.go
group: windows
proof: Built, with its Windows test (TestWindowCapture) written but never run. As far as I know this has not run on your PC yet.
again: After you've recorded one window with 1.7.1 or newer.
### Codes and helpers
at: //go:build windows
does: The codes for Windows' newer capture and small helpers to call it.
why: Checked against the official headers.
others: A library.
breaks: One wrong number crashes the app. That's why there's a note on disk for the first try.
notice: The app vanishes when you record one window.
### The fast way: one window
at: func newWGCWindow(
does: Sets up the graphics card to hand over one window's own picture, also when it's covered, without the yellow frame on Windows 11.
why: The slow way took 38 ms a picture at 4K, too slow for 30 a second.
others: Record the whole screen and cut the window out: covered parts would be wrong.
breaks: The setup has a fixed order of ten steps.
notice: The log says "graphics card window capture not available".
### Taking the newest picture
at: func (w *wgcWindow) kind(
does: Takes the newest picture, throws away older ones, follows a window that changes size, and tells when it's minimized.
why: Only the newest matters. Older ones would make the video lag.
others: Take every one in order.
breaks: Each picture must be given back to Windows, or it stops sending after two.
notice: The picture of the window stands still.
### Which way for a window
at: // newWindowCapturer prefers
does: Tries the fast way with a note on disk, and uses the slow way if the last try ended in a crash.
why: One crash is bad, a crash every time would make the app useless.
others: A switch in Settings.
breaks: The note is only cleared by a good try or a new version.
notice: One window stays choppy.
problem: P13

## file: web/index.html
group: page
proof: native_e2e clicks through the page in a real browser.
again: When you want the app to look or work differently.
### Page: how it looks
at: <!DOCTYPE html>
does: Colours, sizes and layout of everything.
why: One file with no outside parts, so it opens at once and works offline.
others: A framework such as React: more code than the page itself.
breaks: The code finds parts of the page by name. Rename one and that button dies.
notice: Something overlaps or is missing.
### Page: main window
at: <body>
does: The picker with small pictures, the red button, the time, the meters and the buttons while recording.
why: You asked for no pop-ups: everything you need is on the first screen.
others: Windows' own picker.
breaks: The code finds each part by its name.
notice: A button does nothing.
### Page: Settings, Recordings and the pop-up windows
at: <div class="drawer" id="setDrawer"
does: The Settings and Recordings panels, and the windows for What's new, chapters and trimming.
why: Out of the way until you want them.
others: One long page: that's how it was before 1.3.0.
breaks: The code finds each part by its name.
notice: A panel doesn't open.
### Page: what's new
at: "use strict";
does: The list of changes for each version.
why: So you can see what was added and where.
others: Only on GitHub.
breaks: The top one should be the version in the program. Nothing checks that.
notice: What's new is behind.
link: Version and the page files | the version is also written there
### Page: asking the program
at: const TOKEN = new URLSearchParams
does: The one way the page talks to the program, with the secret that proves it's this page.
why: Errors come back as a readable sentence everywhere.
others: Each button its own way.
breaks: Every button on the page goes through here.
notice: Nothing on the page works.
### Page: times and sizes in words
at: // ---------- formatting ----------
does: Shows time, size and date the way you read them.
why: One place, so they look the same everywhere.
others: Let each list do its own.
breaks: The chapters you copy for YouTube use the same time format.
notice: Odd times or sizes.
### Page: drawing it from the settings
at: // ---------- drawing the page ----------
does: Sets every switch, slider and note to match the settings, and draws the list of recordings with its buttons.
why: Always redraw everything from what's saved. Then the page can't disagree with the program.
others: Change only the part you clicked.
breaks: A new setting needs a line here, a control on the page and a check in the program.
notice: A switch shows the wrong state.
### Page: chapters
at: // ---------- chapters ----------
does: Name your marks and copy them for YouTube. Warns if YouTube won't accept them.
why: YouTube wants at least three, of 10 seconds or more, starting at 0:00.
others: Upload them for you: needs access to your YouTube account.
breaks: Saved when you close it. If saving fails, nothing is said.
proof: list_e2e.
notice: Chapter names are gone.
### Page: trimming
at: // ---------- trimming ----------
does: The video with two handles, play the piece, save a picture, keep or cut out.
why: Only two choices, because those are what you need most.
others: A full editor: you have Kerf for that.
breaks: The handles jump to the places the program says are allowed.
proof: trim_e2e.
notice: Handles don't move, or the video stays black.
### Page: room on the disk
at: // How much fits on the disk
does: Says how many minutes still fit, but only when it matters.
why: You don't need it with a nearly empty disk.
others: Always show it.
breaks: Uses the same 500 MB spare as the program, and only looks at the videos drive.
proof: list_e2e.
notice: Warns wrongly, or doesn't warn.
problem: P3
### Page: what you see in each state
at: function isWaiting(
does: Shows and hides buttons for ready, recording, paused, waiting and saving.
why: One place decides, so you can't get two buttons that don't belong together.
others: Every button decides for itself.
breaks: Forget to call it after a change and the page shows the old state.
notice: A button is missing while recording.
### Page: saving settings
at: // ---------- settings ----------
does: Shows a change at once, then saves it.
why: Feels instant.
others: Wait for the program first.
breaks: Two quick changes both send all settings. The last one wins.
notice: A setting jumps back after a second.
### Page: file size and time sums
at: // ---------- recording ----------
does: Picks the file type for the old way, works out how many MB a minute, and the time on screen.
why: The size note is about your screen, not a general guess.
others: Ask the program for the number: then the sum would exist once instead of twice.
breaks: The same sum is in the program.
proof: TestBitrateMatchesPage.
notice: The MB a minute note is far off.
### Page: the title, time and sound meter
at: let lastTitle = "";
does: Four times a second it updates the time, the status line, the window title and the floating control.
why: The title only goes out when it changes, which keeps it light.
others: Let the program push it.
breaks: The floating control shows what's sent from here. If the page hangs, its time stands still.
notice: The time stops while the recording goes on.
### Page: the old Browser way
at: async function start(forceBrowser)
does: Records through the browser engine and sends the pieces to the program.
why: Plan B for a PC where the normal way won't start.
others: Remove it. You don't use it, and it's the largest part of the page's code.
breaks: The red button, Pause and Stop all pass through here first.
proof: rec_test.py.
notice: "Try the old way" fails.
### Page: pause and stop
at: function togglePause(
does: Pause and Stop for both ways, and the "Saved" card afterwards.
why: Pressing Stop twice can't stop twice.
others: Separate buttons for each way.
breaks: Stopping only counts as done when the window is back. Until then a new Stop is ignored for a split second.
notice: Stuck on "Saving…".
### Page: picking and switching what's recorded
at: // ---------- the windows engine ----------
does: The grid of screens and windows, what's chosen, and switching while recording.
why: A single click during a recording only selects. You confirm, so you can't switch by accident.
others: Switch at once on click.
breaks: If the chosen window is closed, it goes back to Screen 1 and says so.
notice: The wrong thing is recorded.
### Page: opening panels and their switches
at: // ---------- the Settings and Recordings panels ----------
does: Opens and closes the panels and connects several switches to their settings.
why: Escape or a click beside it closes them.
others: Separate windows.
breaks: The webcam is turned off when Settings closes, unless you're recording.
notice: The webcam light stays on.
### Page: starting and following a recording
at: async function startNative(
does: Starts the webcam, hides the window, starts recording, then asks four times a second how it goes. Shows warnings and saves by itself when the disk is nearly full.
why: The webcam starts first so it's there from the first picture.
others: Let the program push news to the page.
breaks: The names of everything it reads come from the program. If the program stops answering, the page keeps saying "Recording" and doesn't warn you.
notice: A warning that's wrong, or none at all.
problem: P3
### Page: I messed up and Mark
at: // ---------- "I messed up" ----------
does: The buttons, the 8 seconds to put it back, and a short message in the title and on the floating control.
why: While you record the window is hidden, so the message has to be on the floating control.
others: A sound: it would be in your recording.
breaks: After stopping, "Put back" can still be on the button for a few seconds in a new recording. Seen in the code, not proven.
notice: No confirmation after pressing.
### Page: the last 30 seconds
at: // ---------- the last 30 seconds ----------
does: Turns it on and off and saves a clip.
why: Off by default, because it costs power.
others: Always on, like a game's replay.
breaks: It has to be restarted after every setting that changes the picture or sound.
notice: "Can't keep the last 30 seconds".
### Page: part of a screen
at: // ---------- part of a screen ----------
does: Drag a box over a picture of your screen.
why: On a picture inside the app, so nothing covers your real screen.
others: A box over the real screen, like Snipping Tool: more precise, and a good later upgrade.
breaks: The box is sent as real screen dots, not as what you see.
notice: The box is slightly off.
### Page: private windows
at: // ---------- private windows ----------
does: Buttons for each open program to black it out.
why: Pick from what's open instead of typing file names.
others: A list you type.
breaks: Compares names without capitals, like the program does.
notice: A program isn't in the list: open it first.
### Page: webcam
at: // ---------- webcam ----------
does: Shows your webcam in Settings and sends about 30 small pictures a second to the program while recording.
why: It runs apart from the page, because Windows slows pages down when they're minimized.
others: Let the program open the webcam.
breaks: The picture is sent raw, at a size the program checks.
notice: The webcam freezes when the window is hidden.
### Page: microphones
at: // ---------- microphones ----------
does: Fills the list of microphones for both ways.
why: A chosen one that's gone falls back to Windows' default.
others: Hide the choice.
breaks: The two ways store the microphone separately.
notice: Another microphone than you chose is used.
### Page: connecting the buttons
at: // ---------- wiring ----------
does: Connects buttons to what they do, and looks for new windows every 5 seconds.
why: Not while recording or hidden, to stay light.
others: Let the program say when a window opens.
breaks: A button without a line here does nothing.
notice: A new window takes a few seconds to show up.
### Page: updates
at: // ---------- updates ----------
does: Checks every 10 minutes and shows the Update button.
why: Never by itself: you decide when.
others: Update when you close the app.
breaks: Relies on the program finding the file.
proof: update_e2e.
notice: No Update button.
problem: P11
### Page: shortcuts and closing
at: // The Ctrl+Alt+R hotkey
does: What happens on a shortcut or a floating button, saving when you close the window, and starting the page.
why: The program only says "stop was pressed". The page knows what state it's in.
others: Handle shortcuts in the program: Stop would then work even if the page hangs. Worth considering.
breaks: The program calls these by name: onPill, onHotkey and closeRequested.
notice: A shortcut does nothing although the page shows it.
link: Shortcuts that work everywhere | calls these by name

## file: mode.go
group: phone
again: When a third app would share the engine.
### Which of the two programs is this
at: package main
does: One word when building decides: Screen Recorder, or Phone and Screen Recorder, with its own name, folder and page.
why: A fix in one is a fix in both.
others: Copy the code: every fix would have to be done twice.
breaks: A change to the engine changes both programs. Test both.
proof: phone_e2e and native_e2e.
notice: One app opens the other.

## file: phone.go
group: phone
proof: phone_e2e with a pretend phone. A real phone on your Wi-Fi: not tested, as far as I know.
again: After you've used it with your real phone.
### Messages to and from the phone
at: package main
does: A mailbox for each side. The phone waits until there's something new.
why: Works through every home router, also when the Wi-Fi drops for a moment.
others: A steady connection (WebSocket): faster, but it needs repair code after each drop.
breaks: Old messages are thrown away after 300.
notice: The phone says "Connecting…" forever.
### The secure page for the phone
at: // lanIPs lists
does: Finds your PC's address on your network, makes its own certificate and opens the page there, with a long secret in the address.
why: Phones only allow the camera on a secure page. Your phone warns once because the PC made the certificate itself.
others: Go through a website: no warning, but your video would leave your home.
breaks: A new address means a new certificate and another warning on the phone.
notice: The phone can't open the page. Often it's the firewall.
### What the phone can do
at: func nowMS(
does: Receives the phone's video in numbered pieces. A piece that comes twice counts once, a missing one is asked for again.
why: The phone records by itself, so bad Wi-Fi delays the video but doesn't hurt it.
others: Record the live picture: simpler, but it would show every hiccup.
breaks: The piece number is the only thing that keeps the file whole.
proof: phone_e2e. The new stuck-piece test fails.
notice: "Sending, 5 s behind" keeps growing.
problem: P15
### Finishing the phone's video
at: // closeTake finishes
does: Closes the phone's file, puts the length in, and writes how to line it up with the screen video.
why: The two never start at exactly the same moment, so it tells you the difference.
others: Cut the longer one automatically: that's a good next step.
breaks: The difference is only as good as the phone's clock check.
notice: The two videos don't line up.
### What the PC window can ask
at: var takeName
does: The address for the code, the list of takes, starting and closing a take.
why: Each take gets its own folder with both videos.
others: All in one folder with long names.
breaks: The list recognises a take by its folder name, so a renamed folder disappears from it.
notice: A take isn't in the list.

## file: web/duo.html
group: phone
proof: phone_e2e.
again: After you've used it with your real phone.
### The PC's window of the phone app
at: <!DOCTYPE html>
does: The code to scan, the live picture, the record button, and the list of takes.
why: Both videos start and stop with one button.
others: The same page as Screen Recorder with one more option: fuller and harder to follow.
breaks: The webcam part and the time format are copies of the ones in the other page.
notice: The code doesn't show, or the live picture stays black.

## file: web/phone.html
group: phone
proof: phone_e2e.
again: After you've used it with your real phone.
### The page on your phone
at: <!DOCTYPE html>
does: Camera, light, microphone and quality. It records on the phone, sends the pieces and catches up after a drop.
why: No app to install.
others: A real Android app: keeps going with the screen off, better camera control.
breaks: A browser stops the camera when you leave the page. The pieces wait in the phone's memory until they're sent.
notice: The phone's video has a gap.

## file: web/qrcode.js
group: outside
### Making the square code
at: 
does: Draws the code you scan. Made by Kazuhiko Arase, free to use (MIT).
why: A known, small and finished piece.
others: Write our own: no reason to.
breaks: Only the phone app uses it.
proof: phone_e2e reads the code back.
notice: Your phone doesn't recognise the code.
again: Never.

## file: main_other.go
group: tests
### The pretend Windows
at: //go:build !windows
does: Lets the whole app run on my test machine, with a pretend folder picker, disk and window.
why: So the page and the server can be tested without your PC.
others: Test by hand on your PC each time.
breaks: Must offer everything the real one does.
proof: Every page test.
notice: Tests don't start.
again: When something is added to the real one.
link: What the program needs from Windows | the same list

## file: native_fake.go
group: tests
### Pretend screens and sound
at: //go:build !windows
does: A screen that flashes and a sound that beeps at the same moment, plus a pretend voice.
why: If flash and beep are still together in the finished video, the timing is right. That's how sound and picture are checked.
others: Record something real and look: can't be repeated exactly.
breaks: It's perfect: its clock never drifts and it never hiccups. That's exactly why P1 and P2 stayed hidden.
proof: It is the test.
notice: Tests pass but your PC shows a problem.
again: Add a mode with a slightly wrong clock when P1 is fixed.
problem: P1, P2

## file: known_problems_test.go
group: tests
### The problems this map found
at: //go:build !windows
does: Shows each problem by running the real code. A test fails as long as its problem is there.
why: So "fixed" means it was seen working, not believed.
others: Only write them down.
breaks: Skipped in normal test runs, so they never block a build.
proof: Ran on 12-24: ten problems shown, one suspect turned out to be fine.
notice: One passes: then that problem is solved.
again: After each fix.

## file: rec_test.go
group: tests
### Tests: recording
at: //go:build !windows
does: Records with the pretend screen: plain, with cuts, fast-forward, part of a screen and the last 30 seconds, and checks flash against beep. Also zoom, private windows, webcam and noise.
why: Checks the finished video, not only the steps.
others: Test each step alone: that misses what goes wrong between them.
breaks: The longest recording is about 15 seconds.
proof: All pass (12-22).
notice: One fails after a change.
again: Add a test for losing the fast capture.

## file: voice_test.go
group: tests
### Tests: voice
at: package main
does: Real and made-up voices, noise, typing, the first word, pause and fast-forward.
why: These rules are easy to break without noticing.
others: Try it by talking.
breaks: Only a few voices.
proof: All pass (12-22).
notice: One fails after a change.
again: Add your own voice.

## file: native_test.go
group: tests
### Tests: sound forms, mixing and the clock
at: package main
does: Every sound form a microphone can give, silence, pause, mixing, and that page and program agree on file size.
why: A wrong form gives loud noise instead of a voice.
others: Try many microphones.
breaks: Nothing.
proof: All pass (12-22).
notice: One fails after a change.
again: Never.

## file: nv12_test.go
group: tests
### Tests: colours, sizes and pointer
at: package main
does: Checks colours, shrinking, black bars, the pointer and the speed.
why: Colours that are slightly off are hard to see but easy to measure.
others: Look at a video.
breaks: Nothing.
proof: All pass (12-22).
notice: One fails after a change.
again: Never.

## file: mp4join_test.go
group: tests
### Tests: joining, and your own recording
at: package main
does: Joins pieces and compares, and reads your real recording from 12-20.
why: Windows writes MP4s in an unusual way that only a real file shows.
others: Only made-up files.
breaks: Needs a copy of your recording, or that test is skipped.
proof: All pass (12-22).
notice: One fails after a change.
again: Add a recording from 1.8.0.

## file: mp4fix_test.go
group: tests
### Tests: the length fix
at: package main
does: Puts lengths into MP4 and WebM files and reads them back.
why: A wrong length can make a file unplayable.
others: None.
breaks: Nothing.
proof: All pass (12-22).
notice: One fails after a change.
again: Goes when the old Browser way goes.

## file: trim_test.go
group: tests
### Tests: trimming
at: package main
does: Keeps a piece, cuts a piece, and checks that the original isn't touched.
why: The original is your only copy.
others: None.
breaks: Nothing.
proof: All pass (12-22).
notice: One fails after a change.
again: Never.

## file: list_test.go
group: tests
### Tests: chapters, names and room
at: //go:build !windows
does: Chapters after cuts, names Windows accepts, changing sound device, enough room.
why: Small rules with many exceptions.
others: None.
breaks: Nothing.
proof: All pass (12-22).
notice: One fails after a change.
again: Never.

## file: update_test.go
group: tests
### Tests: updating
at: package main
does: Finds the newest version, refuses a fake one, and swaps with a way back.
why: A bad update could leave you without a working app.
others: None.
breaks: Nothing.
proof: All pass (12-22).
notice: One fails after a change.
again: When P11 is fixed.

## file: capture_windows_test.go
group: tests
### Tests that need Windows
at: //go:build windows
does: Records a real window the fast way and takes a shortcut that's in use.
why: These can't be pretended.
others: None.
breaks: Nothing.
proof: Never run: my test machine isn't Windows.
notice: Not applicable until it runs on your PC.
again: A next step: a small self-test button you press once, which sends me the result.

## file: tests/native_e2e.py
group: tests
### Page test: everything a person clicks
at: import os, json
does: Opens the page in a real browser and goes through recording, settings, switching, errors and closing.
why: The program and page can each be right and still not fit together.
others: Click through by hand.
breaks: Finds buttons by their names on the page.
proof: 62 of 62 (12-22).
notice: One fails after a change.
again: With each new button.

## file: tests/list_e2e.py
group: tests
### Page test: the list, chapters and room
at: import
does: Rename, chapters, save a picture and the disk warning.
why: As above.
others: By hand.
breaks: Finds buttons by their names on the page.
proof: 13 of 13 (12-22).
notice: One fails after a change.
again: With each new button.

## file: tests/trim_e2e.py
group: tests
### Page test: trimming
at: import
does: Opens Trim, moves the handles, keeps and cuts.
why: As above.
others: By hand.
breaks: Finds buttons by their names on the page.
proof: Passes (12-22).
notice: One fails after a change.
again: With each new button.

## file: tests/phone_e2e.py
group: tests
### Page test: the phone app
at: import
does: A pretend phone connects, records, loses the Wi-Fi and catches up.
why: As above.
others: With a real phone, which is still to be done.
breaks: The pretend phone is a normal browser.
proof: All good (12-22).
notice: One fails after a change.
again: After you've used a real phone.

## file: tests/update_e2e.py
group: tests
### Page test: updating itself
at: import
does: Builds a newer version, lets the app find it, and checks the new one takes over.
why: As above.
others: By hand.
breaks: Needs two builds.
proof: Passed in its last run, before 1.8.0. Not run again since.
notice: It fails after a change.
again: When P11 is fixed.

## file: tests/rec_test.py
group: tests
### Page test: the old Browser way
at: import
does: Records through the browser engine and checks the file.
why: The plan B should work when it's needed.
others: Remove it together with the old way.
breaks: Nothing.
proof: Passed in an early version. Not run since the new way came, so take it as not proven.
notice: It fails after a change.
again: When we decide about the old way.

## file: README.md
group: outside
### How to build and test it
at: # 
does: Explains for the next Claude chat how the code is laid out, built and tested.
why: So nobody has to start from zero.
others: This map now says most of it in more detail.
breaks: Nothing.
proof: The build line was used for every version.
notice: Building doesn't work as written.
again: With each big change.

## file: go.mod
group: outside
### Borrowed code we lean on
at: module
does: Names the three borrowed pieces, which are copied into the project: the web view window (go-webview2, MIT), its loader (go-winloader) and Go's own Windows calls (BSD).
why: Copied in, so it still builds in ten years without internet.
others: Download them at each build.
breaks: The web view copy has our own changes, for closing safely. Replacing it with a fresh copy loses those.
proof: Every build.
notice: The program doesn't build, or closes without saving.
again: When Windows' web view changes.
