package main

import (
	"fmt"
	"log"
	"math/rand"
	"os"
	"sort"
	"time"

	"gopkg.in/yaml.v3"
)

type TopicFile struct {
	Topics []Topic `yaml:"topics"`
}

func LoadTopics(path string) []Topic {
	data, err := os.ReadFile(path)
	if err != nil {
		log.Fatalf("failed to read topics file: %v", err)
	}
	var tf TopicFile
	if err := yaml.Unmarshal(data, &tf); err != nil {
		log.Fatalf("failed to parse topics YAML: %v", err)
	}
	for i := range tf.Topics {
		tf.Topics[i].SortOrder = i
	}
	return tf.Topics
}

func SyncTopics(db *DB, topics []Topic) {
	for _, t := range topics {
		if err := db.UpsertTopic(t); err != nil {
			log.Printf("failed to upsert topic %s: %v", t.ID, err)
		}
		if err := db.EnsureTopicState(t.ID); err != nil {
			log.Printf("failed to ensure topic state %s: %v", t.ID, err)
		}
	}
	log.Printf("synced %d topics", len(topics))
}

// PickTopic selects a topic for review, prioritizing due topics by FSRS scheduling.
func PickTopic(db *DB) (*TopicWithState, error) {
	topics, err := db.GetAllTopicsWithState()
	if err != nil {
		return nil, err
	}
	if len(topics) == 0 {
		return nil, nil
	}

	now := time.Now()

	// First: pick from topics that are due (past their due date)
	var dueTopics []TopicWithState
	for _, t := range topics {
		if t.TimesSeen == 0 {
			continue
		}
		if t.Due == nil {
			continue
		}
		dueTime, err := time.Parse("2006-01-02 15:04:05", *t.Due)
		if err != nil {
			continue
		}
		if now.After(dueTime) || now.Equal(dueTime) {
			dueTopics = append(dueTopics, t)
		}
	}

	if len(dueTopics) > 0 {
		// Sort by stability ascending (most critical first)
		sort.Slice(dueTopics, func(i, j int) bool {
			return dueTopics[i].Stability < dueTopics[j].Stability
		})
		// Pick from top 3 with some randomness
		topN := min(3, len(dueTopics))
		return &dueTopics[rand.Intn(topN)], nil
	}

	// Fallback: pick from unseen topics
	var unseen []TopicWithState
	for _, t := range topics {
		if t.TimesSeen == 0 {
			unseen = append(unseen, t)
		}
	}
	if len(unseen) > 0 {
		return &unseen[rand.Intn(len(unseen))], nil
	}

	// Last resort: pick from topics with lowest stability (most need review)
	sort.Slice(topics, func(i, j int) bool {
		return topics[i].Stability < topics[j].Stability
	})
	topN := min(5, len(topics))
	return &topics[rand.Intn(topN)], nil
}

// PickTopicsForRefinement picks 2-3 topics for daily learning point refinement.
// Priority: stale learning points > seen topics with 0 points > unseen topics.
func PickTopicsForRefinement(db *DB) ([]TopicWithState, error) {
	topics, err := db.GetAllTopicsWithState()
	if err != nil {
		return nil, err
	}
	if len(topics) == 0 {
		return nil, nil
	}

	var stale, needsSeeding, unseen []TopicWithState
	for _, t := range topics {
		if t.TimesSeen == 0 {
			unseen = append(unseen, t)
			continue
		}
		count := db.CountLearningPointsForTopic(t.ID)
		if count == 0 {
			needsSeeding = append(needsSeeding, t)
		} else {
			stale = append(stale, t)
		}
	}

	// Sort stale topics by learning point staleness (lowest stability first as proxy)
	sort.Slice(stale, func(i, j int) bool {
		return stale[i].Stability < stale[j].Stability
	})

	var result []TopicWithState
	target := 3

	// First: stale topics (have points that need refinement)
	for _, t := range stale {
		if len(result) >= target {
			break
		}
		result = append(result, t)
	}

	// Second: seen topics with 0 learning points (need seeding)
	for _, t := range needsSeeding {
		if len(result) >= target {
			break
		}
		result = append(result, t)
	}

	// Third: unseen topics (introduce new material)
	if len(unseen) > 0 && len(result) < target {
		// Pick randomly from unseen
		rand.Shuffle(len(unseen), func(i, j int) {
			unseen[i], unseen[j] = unseen[j], unseen[i]
		})
		for _, t := range unseen {
			if len(result) >= target {
				break
			}
			result = append(result, t)
		}
	}

	return result, nil
}

// PickWeeklyQuizTopics selects topics for the weekly quiz based on FSRS state.
func PickWeeklyQuizTopics(db *DB, count int) ([]TopicWithState, error) {
	topics, err := db.GetAllTopicsWithState()
	if err != nil {
		return nil, err
	}

	var seen []TopicWithState
	for _, t := range topics {
		if t.TimesSeen > 0 {
			seen = append(seen, t)
		}
	}
	if len(seen) == 0 {
		return nil, nil
	}

	// Sort by stability ascending (most critical/weak first)
	sort.Slice(seen, func(i, j int) bool {
		return seen[i].Stability < seen[j].Stability
	})

	if len(seen) > count {
		seen = seen[:count]
	}
	return seen, nil
}

// PickDueTopics returns all topics currently due for review.
func PickDueTopics(db *DB) ([]TopicWithState, error) {
	topics, err := db.GetAllTopicsWithState()
	if err != nil {
		return nil, err
	}

	now := time.Now()
	var due []TopicWithState
	for _, t := range topics {
		if t.TimesSeen == 0 || t.Due == nil {
			continue
		}
		dueTime, err := time.Parse("2006-01-02 15:04:05", *t.Due)
		if err != nil {
			continue
		}
		if now.After(dueTime) || now.Equal(dueTime) {
			due = append(due, t)
		}
	}

	// Sort by stability ascending (critical first)
	sort.Slice(due, func(i, j int) bool {
		return due[i].Stability < due[j].Stability
	})

	return due, nil
}

// UpdateStreak recalculates and stores the current streak.
func UpdateStreak(db *DB) {
	streak := db.calcStreak()
	db.SetConfig("current_streak", fmt.Sprintf("%d", streak))
}
