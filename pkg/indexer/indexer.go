package indexer

import (
	"context"
	"fmt"
	"sync"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/cache"
)

type PodInfo struct {
	UID        string
	Name       string
	Namespace  string
	NodeName   string
	Deployment string
}

type Indexer struct {
	Client  *kubernetes.Clientset
	factory informers.SharedInformerFactory

	mu   sync.RWMutex
	pods map[string]PodInfo
	rs   map[string]*appsv1.ReplicaSet
	dps  map[string]*appsv1.Deployment
}

func New(ctx context.Context) (*Indexer, error) {
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, err
	}
	cli, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, err
	}

	f := informers.NewSharedInformerFactory(cli, 0)
	ix := &Indexer{
		Client:  cli,
		factory: f,
		pods:    make(map[string]PodInfo),
		rs:      make(map[string]*appsv1.ReplicaSet),
		dps:     make(map[string]*appsv1.Deployment),
	}

	// Pods
	podInf := f.Core().V1().Pods().Informer()
	podInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    ix.onPod,
		UpdateFunc: func(_, obj interface{}) { ix.onPod(obj) },
		DeleteFunc: ix.onPodDelete,
	})

	// ReplicaSets
	rsInf := f.Apps().V1().ReplicaSets().Informer()
	rsInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    ix.onRS,
		UpdateFunc: func(_, obj interface{}) { ix.onRS(obj) },
		DeleteFunc: ix.onRSDelete,
	})

	// Deployments
	dpInf := f.Apps().V1().Deployments().Informer()
	dpInf.AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc:    ix.onDP,
		UpdateFunc: func(_, obj interface{}) { ix.onDP(obj) },
		DeleteFunc: ix.onDPDelete,
	})

	f.Start(ctx.Done())
	f.WaitForCacheSync(ctx.Done())
	return ix, nil
}

func key(ns, name string) string { return ns + "/" + name }

func (ix *Indexer) onPod(obj interface{}) {
	p := obj.(*corev1.Pod)
	dp := ix.resolveDeployment(p)
	ix.mu.Lock()
	ix.pods[key(p.Namespace, p.Name)] = PodInfo{
		UID:       string(p.UID),
		Name:      p.Name,
		Namespace: p.Namespace,
		NodeName:  p.Spec.NodeName,
		Deployment: dp,
	}
	ix.mu.Unlock()
}

func (ix *Indexer) onPodDelete(obj interface{}) {
	p := obj.(*corev1.Pod)
	ix.mu.Lock()
	delete(ix.pods, key(p.Namespace, p.Name))
	ix.mu.Unlock()
}

func (ix *Indexer) onRS(obj interface{}) {
	rs := obj.(*appsv1.ReplicaSet)
	ix.mu.Lock()
	ix.rs[key(rs.Namespace, rs.Name)] = rs
	ix.mu.Unlock()
}

func (ix *Indexer) onRSDelete(obj interface{}) {
	rs := obj.(*appsv1.ReplicaSet)
	ix.mu.Lock()
	delete(ix.rs, key(rs.Namespace, rs.Name))
	ix.mu.Unlock()
}

func (ix *Indexer) onDP(obj interface{}) {
	dp := obj.(*appsv1.Deployment)
	ix.mu.Lock()
	ix.dps[key(dp.Namespace, dp.Name)] = dp
	ix.mu.Unlock()
}

func (ix *Indexer) onDPDelete(obj interface{}) {
	dp := obj.(*appsv1.Deployment)
	ix.mu.Lock()
	delete(ix.dps, key(dp.Namespace, dp.Name))
	ix.mu.Unlock()
}

// RS → Deployment 오너 추적
func (ix *Indexer) resolveDeployment(p *corev1.Pod) string {
	for _, ow := range p.OwnerReferences {
		if ow.Controller != nil && *ow.Controller && ow.Kind == "ReplicaSet" {
			ix.mu.RLock()
			rs := ix.rs[key(p.Namespace, ow.Name)]
			ix.mu.RUnlock()
			if rs != nil {
				for _, ow2 := range rs.OwnerReferences {
					if ow2.Controller != nil && *ow2.Controller && ow2.Kind == "Deployment" {
						return ow2.Name
					}
				}
			}
		}
	}
	return ""
}

func (ix *Indexer) ListPodsOnNode(node string) []PodInfo {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	out := []PodInfo{}
	for _, p := range ix.pods {
		if p.NodeName == node {
			out = append(out, p)
		}
	}
	return out
}

func (ix *Indexer) ListNamespaces() ([]string, error) {
	ns, err := ix.Client.CoreV1().Namespaces().List(
		context.TODO(),
		metav1.ListOptions{LabelSelector: labels.Everything().String()},
	)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(ns.Items))
	for _, n := range ns.Items {
		out = append(out, n.Name)
	}
	return out, nil
}

func (ix *Indexer) DeploymentOf(ns, pod string) string {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	if pi, ok := ix.pods[key(ns, pod)]; ok {
		return pi.Deployment
	}
	return ""
}

func (ix *Indexer) String() string {
	ix.mu.RLock()
	defer ix.mu.RUnlock()
	return fmt.Sprintf("pods=%d rs=%d dp=%d", len(ix.pods), len(ix.rs), len(ix.dps))
}
