---
title: Blitz 1.10.3
weight: 1
---

Blitz 1.10.3 adds **OpenAI Realtime** as a desktop voice engine. Talk to your existing workspace agent, steer it while it works, and hear a short summary of what changed and how the checks went. No Google setup is required for this engine.

### Get started

1. Open **Settings › Personality › Voice** and turn voice on. It's off by default, and a workspace can't enable it for you.
2. Select **OpenAI Realtime** and add an OpenAI API key, or set `OPENAI_API_KEY` on the machine running Blitz. Your ChatGPT sign-in still works for ordinary chat, but a ChatGPT subscription doesn't cover Realtime API usage.
3. Choose a supported model and voice, then use **Play** to hear a sample without opening the microphone. Click the microphone in the chat composer or press ⌥⌘V to start a conversation.

### What's new

- **Talk to the agent you already use.** Spoken tasks go through the same path as typed requests, with the same sandbox, permissions, and Changes view. Ask for status, steer or stop a running task, or speak over a reply to interrupt it. For a spoken approval, start a new hold after the approval card appears; a clear yes allows the action once. In tap-to-talk mode, approve in the window.
- **Hear a personality before saving it.** With OpenAI Realtime selected, **Try it** reads a sample answer aloud and shows the transcript without opening the microphone or sending workspace context. If the active personality's instructions change during a conversation, reopen the microphone to use the new instructions. For Google Cloud voices, the **Locale** setting is now labeled **Spoken language & accent**.
- **Keep your existing setup.** Automatic still chooses between Gemini Live and Google Cloud; it never selects OpenAI Realtime. OpenAI Realtime follows your personality's instructions but uses its own voice rather than Google's locale, speed, or pitch settings.

During an OpenAI Realtime conversation, the Blitz daemon sends microphone audio to OpenAI. Blitz keeps transcripts in the conversation but doesn't save audio. See the [Voice guide](../guide/voice.md) for setup, listening modes, and billing details.
