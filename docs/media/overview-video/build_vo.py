# Lays scene slots around each VO line and mixes assets/narration.wav. Prints scene starts/durations.
import json, subprocess
durs = [float(subprocess.check_output(["ffprobe","-v","error","-show_entries","format=duration","-of","csv=p=0",f"assets/vo/s{i}.wav"])) for i in range(1,10)]
LEAD, TAIL = 0.5, 0.8
scenes, t = [], 0.0
for i, d in enumerate(durs):
    slot = round(LEAD + d + TAIL + (3.0 if i == 8 else 0) + (0.4 if i == 0 else 0), 2)
    lead = LEAD + (0.4 if i == 0 else 0)
    scenes.append({"id": f"s{i+1}", "start": round(t, 2), "duration": slot, "vo": round(t + lead, 2), "vo_dur": round(d, 3)})
    t += slot
inputs, filt = [], []
for i, s in enumerate(scenes):
    inputs += ["-i", f"assets/vo/{s['id']}.wav"]
    ms = int(s["vo"] * 1000)
    filt.append(f"[{i}]adelay={ms}|{ms}[a{i}]")
filt.append("".join(f"[a{i}]" for i in range(9)) + f"amix=inputs=9:normalize=0,apad,atrim=0:{t:.2f},loudnorm=I=-16:TP=-1.5:LRA=11[out]")
subprocess.run(["ffmpeg","-y","-v","error",*inputs,"-filter_complex",";".join(filt),"-map","[out]","-ar","44100","-ac","1","assets/narration.wav"], check=True)
json.dump({"total": round(t, 2), "scenes": scenes}, open("timing.json", "w"), indent=1)
print(json.dumps({"total": round(t, 2), "scenes": scenes}, indent=1))
