/*
 * Tencent is pleased to support the open source community by making Blueking Container Service available.
 * Copyright (C) 2019 THL A29 Limited, a Tencent company. All rights reserved.
 * Licensed under the MIT License (the "License"); you may not use this file except
 * in compliance with the License. You may obtain a copy of the License at
 * http://opensource.org/licenses/MIT
 * Unless required by applicable law or agreed to in writing, software distributed under
 * the License is distributed on an "AS IS" BASIS, WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND,
 * either express or implied. See the License for the specific language governing permissions and
 * limitations under the License.
 */

package multicluster

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/config"
	resCsts "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/constants"
	"github.com/Tencent/bk-bcs/bcs-services/cluster-resources/pkg/resource/formatter"
	clusterresources "github.com/Tencent/bk-bcs/bcs-services/cluster-resources/proto/cluster-resources"
)

func TestInBlacklist(t *testing.T) {
	blacklist := []config.ProjectClusterConf{
		{ProjectCode: "a", ClusterIDReg: ".*$"},
		{ProjectCode: "b", ClusterIDReg: "^(c|xxx)$"},
		{ProjectCode: "c", ClusterIDReg: ""},
	}
	config.G.MultiCluster.BlacklistForAPIServerQuery = blacklist

	// same projectCode, wild cluster id
	assert.True(t, inBlackList("a", []*clusterresources.ClusterNamespaces{{ClusterID: "xxx"}}),
		"InBlacklist failed")
	// same projectCode, match clusterID
	assert.True(t, inBlackList("b", []*clusterresources.ClusterNamespaces{{ClusterID: "c"}}),
		"InBlacklist failed")
	// same projectCode, match clusterID
	assert.True(t, inBlackList("b", []*clusterresources.ClusterNamespaces{{ClusterID: "xxx"}}),
		"InBlacklist failed")
	// same projectCode, not match clusterID
	assert.True(t, !inBlackList("b", []*clusterresources.ClusterNamespaces{{ClusterID: "a"}}),
		"InBlacklist failed")
	// different projectCode, not match clusterID
	assert.True(t, !inBlackList("x", []*clusterresources.ClusterNamespaces{{ClusterID: "xxx"}}),
		"InBlacklist failed")
	// same projectCode, empty clusterID
	assert.True(t, !inBlackList("c", []*clusterresources.ClusterNamespaces{{ClusterID: "xxx"}}),
		"InBlacklist failed")
}

func TestPruneResourceWithContainerInfo(t *testing.T) {
	podData := map[string]interface{}{
		"apiVersion": "v1",
		"kind":       resCsts.Po,
		"metadata": map[string]interface{}{
			"name":      "test-pod",
			"namespace": "default",
			"uid":       "xxx-uid",
			"ownerReferences": []interface{}{
				map[string]interface{}{"kind": "ReplicaSet", "name": "test-rs"},
			},
		},
		"spec": map[string]interface{}{
			"nodeName": "node-1",
			"containers": []interface{}{
				map[string]interface{}{"name": "aaa", "image": "xxx", "command": []interface{}{"sleep"}},
			},
			"initContainers": []interface{}{
				map[string]interface{}{"name": "bbb", "image": "yyy"},
			},
		},
		"status": map[string]interface{}{
			"hostIP": "127.0.0.1",
			"podIP":  "127.0.0.2",
			"containerStatuses": []interface{}{
				map[string]interface{}{"name": "aaa", "ready": true},
			},
		},
	}
	podManifest := pruneResource(resCsts.Po, podData, formatter.PrunePod)
	assert.Equal(t, []interface{}{
		map[string]interface{}{"kind": "ReplicaSet", "name": "test-rs"},
	}, podManifest["metadata"].(map[string]interface{})["ownerReferences"])
	spec, ok := podManifest["spec"].(map[string]interface{})
	assert.True(t, ok)
	assert.Equal(t, "node-1", spec["nodeName"])
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "aaa", "image": "xxx"},
	}, spec["containers"])
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "bbb", "image": "yyy"},
	}, spec["initContainers"])
	status := podManifest["status"].(map[string]interface{})
	assert.Equal(t, "127.0.0.1", status["hostIP"])
	assert.Equal(t, "127.0.0.2", status["podIP"])
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "aaa", "ready": true},
	}, status["containerStatuses"])

	deployData := map[string]interface{}{
		"apiVersion": "apps/v1",
		"kind":       resCsts.Deploy,
		"metadata":   map[string]interface{}{"name": "test-deploy"},
		"spec": map[string]interface{}{
			"replicas": 1,
			"template": map[string]interface{}{
				"spec": map[string]interface{}{
					"containers": []interface{}{
						map[string]interface{}{"name": "aaa", "image": "xxx"},
					},
					"initContainers": []interface{}{
						map[string]interface{}{"name": "bbb", "image": "yyy"},
					},
				},
			},
		},
	}
	deployManifest := pruneResource(resCsts.Deploy, deployData, formatter.PruneDeploy)
	deploySpec := deployManifest["spec"].(map[string]interface{})
	assert.Equal(t, 1, deploySpec["replicas"])
	deployPodSpec := deploySpec["template"].(map[string]interface{})["spec"].(map[string]interface{})
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "aaa", "image": "xxx"},
	}, deployPodSpec["containers"])
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "bbb", "image": "yyy"},
	}, deployPodSpec["initContainers"])
	assert.Equal(t, []interface{}{},
		deployManifest["metadata"].(map[string]interface{})["ownerReferences"])

	stsData := map[string]interface{}{
		"apiVersion": "apps/v1",
		"kind":       resCsts.STS,
		"metadata":   map[string]interface{}{"name": "test-sts"},
		"spec": map[string]interface{}{
			"replicas": 1,
			"template": map[string]interface{}{
				"spec": map[string]interface{}{
					"containers": []interface{}{
						map[string]interface{}{"name": "aaa", "image": "xxx"},
					},
					"initContainers": []interface{}{
						map[string]interface{}{"name": "bbb", "image": "yyy"},
					},
				},
			},
		},
	}
	stsManifest := pruneResource(resCsts.STS, stsData, formatter.PruneSTS)
	stsSpec := stsManifest["spec"].(map[string]interface{})
	assert.Equal(t, 1, stsSpec["replicas"])
	stsPodSpec := stsSpec["template"].(map[string]interface{})["spec"].(map[string]interface{})
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "aaa", "image": "xxx"},
	}, stsPodSpec["containers"])
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "bbb", "image": "yyy"},
	}, stsPodSpec["initContainers"])

	// 其他资源类型不补充容器数据
	cmManifest := pruneResource(resCsts.CM, map[string]interface{}{},
		func(manifest map[string]interface{}) map[string]interface{} {
			return map[string]interface{}{"kind": resCsts.CM}
		})
	_, ok = cmManifest["spec"]
	assert.False(t, ok)

	// Deployment只有 containers、没有initContainers时返回空数组
	deployNoInitManifest := pruneResource(resCsts.Deploy,
		map[string]interface{}{
			"spec": map[string]interface{}{
				"template": map[string]interface{}{
					"spec": map[string]interface{}{
						"containers": []interface{}{
							map[string]interface{}{"name": "aaa", "image": "xxx"},
						},
					},
				},
			},
		}, formatter.PruneDeploy)
	deployNoInitPodSpec := deployNoInitManifest["spec"].(map[string]interface{})["template"].(map[string]interface{})["spec"].(map[string]interface{})
	assert.Equal(t, []interface{}{}, deployNoInitPodSpec["initContainers"])

	// Pod 未分配 podIP 时返回 nil（JSON 中为 null）
	podNoIPManifest := pruneResource(resCsts.Po, map[string]interface{}{}, formatter.PrunePod)
	assert.Nil(t, podNoIPManifest["status"].(map[string]interface{})["podIP"])
}

func TestPruneResourceWithContainerInfoForWorkloads(t *testing.T) {
	podTemplateData := func() map[string]interface{} {
		return map[string]interface{}{
			"spec": map[string]interface{}{
				"template": map[string]interface{}{
					"spec": map[string]interface{}{
						"containers": []interface{}{
							map[string]interface{}{"name": "aaa", "image": "xxx"},
						},
						"initContainers": []interface{}{
							map[string]interface{}{"name": "bbb", "image": "yyy"},
						},
					},
				},
			},
		}
	}
	for _, kind := range []string{resCsts.DS, resCsts.Job} {
		manifest := pruneResource(kind, podTemplateData(), formatter.GetPruneFunc(kind))
		spec := manifest["spec"].(map[string]interface{})
		podSpec := spec["template"].(map[string]interface{})["spec"].(map[string]interface{})
		assert.Equal(t, []interface{}{
			map[string]interface{}{"name": "aaa", "image": "xxx"},
		}, podSpec["containers"])
		assert.Equal(t, []interface{}{
			map[string]interface{}{"name": "bbb", "image": "yyy"},
		}, podSpec["initContainers"])
	}

	cjData := map[string]interface{}{
		"spec": map[string]interface{}{
			"jobTemplate": map[string]interface{}{
				"spec": map[string]interface{}{
					"template": map[string]interface{}{
						"spec": map[string]interface{}{
							"containers": []interface{}{
								map[string]interface{}{"name": "aaa", "image": "xxx"},
							},
							"initContainers": []interface{}{
								map[string]interface{}{"name": "bbb", "image": "yyy"},
							},
						},
					},
				},
			},
		},
	}
	cjManifest := pruneResource(resCsts.CJ, cjData, formatter.PruneCJ)
	cjSpec := cjManifest["spec"].(map[string]interface{})
	cjJobSpec := cjSpec["jobTemplate"].(map[string]interface{})["spec"].(map[string]interface{})
	cjPodSpec := cjJobSpec["template"].(map[string]interface{})["spec"].(map[string]interface{})
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "aaa", "image": "xxx"},
	}, cjPodSpec["containers"])
	assert.Equal(t, []interface{}{
		map[string]interface{}{"name": "bbb", "image": "yyy"},
	}, cjPodSpec["initContainers"])
}
