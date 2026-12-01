package security

import corev1 "github.com/Lewin671/remote-agent/gen/remoteagent/core/v1"

func lifecycleEff(e *corev1.LifecycleEffect) *corev1.Effect {
	return &corev1.Effect{Domain: &corev1.Effect_Lifecycle{Lifecycle: e}}
}

func storageEff(e *corev1.StorageEffect) *corev1.Effect {
	return &corev1.Effect{Domain: &corev1.Effect_Storage{Storage: e}}
}

func mediaEff(e *corev1.MediaEffect) *corev1.Effect {
	return &corev1.Effect{Domain: &corev1.Effect_Media{Media: e}}
}

func transportEff(e *corev1.TransportEffect) *corev1.Effect {
	return &corev1.Effect{Domain: &corev1.Effect_Transport{Transport: e}}
}

func securityEff(e *corev1.SecurityEffect) *corev1.Effect {
	return &corev1.Effect{Domain: &corev1.Effect_Security{Security: e}}
}
